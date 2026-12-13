/*
Copyright AppsCode Inc. and Contributors
Licensed under the AppsCode Community License 1.0.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at
    https://github.com/appscode/licenses/raw/1.0.0/AppsCode-Community-1.0.0.md
Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package adopt

import (
	"context"
	"fmt"

	core "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	kerr "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

const (
	labelNamespaceName = "kubernetes.io/metadata.name"
	provisionerName    = "kubedb-provisioner"
)

// kubedbPodLabels are labels every pod of the KubeDB Milvus carries.
func kubedbPodLabels(name string) map[string]string {
	return map[string]string{labelInstance: name, labelManagedBy: "kubedb.com"}
}

// netPolMatcher decides which NetworkPolicy selectors and peers cover the
// chart's Milvus pods but not KubeDB's.
type netPolMatcher struct {
	ns       string            // namespace of the Milvus
	nsLabels map[string]string // its labels
	chart    []labels.Set      // pod labels of every chart workload
	kubedb   []labels.Set      // pod labels of every KubeDB PetSet
	// operatorNS are the namespaces of the KubeDB provisioner, which connects to
	// etcd, the object storage and the proxies for its checks.
	operatorNS []string
}

func newNetPolMatcher(ns string, nsLabels map[string]string, name string, src *Source) netPolMatcher {
	m := netPolMatcher{ns: ns, nsLabels: map[string]string{labelNamespaceName: ns}}
	for k, v := range nsLabels {
		m.nsLabels[k] = v
	}
	for _, u := range src.Units {
		m.chart = append(m.chart, labels.Set(src.Templates[u.key()].Labels))
		l := labels.Set(kubedbPodLabels(name))
		for k, v := range kubedbSelector(name, u) {
			l[k] = v
		}
		m.kubedb = append(m.kubedb, l)
	}
	return m
}

func anyMatches(sel *metav1.LabelSelector, sets []labels.Set) bool {
	s, err := metav1.LabelSelectorAsSelector(sel)
	if err != nil {
		return false
	}
	for _, l := range sets {
		if s.Matches(l) {
			return true
		}
	}
	return false
}

// selectsChartOnly reports whether a pod selector in the Milvus namespace picks
// chart pods and no KubeDB pod.
func (m netPolMatcher) selectsChartOnly(sel *metav1.LabelSelector) bool {
	return anyMatches(sel, m.chart) && !anyMatches(sel, m.kubedb)
}

// peerChartOnly reports whether a peer of a policy in namespace policyNS lets
// in (or out to) the chart's pods but not KubeDB's.
func (m netPolMatcher) peerChartOnly(p netv1.NetworkPolicyPeer, policyNS string) bool {
	if p.PodSelector == nil || p.IPBlock != nil {
		return false // a whole namespace or an address range: KubeDB pods are covered alike
	}
	if p.NamespaceSelector == nil {
		if policyNS != m.ns {
			return false
		}
	} else if !anyMatches(p.NamespaceSelector, []labels.Set{m.nsLabels}) {
		return false
	}
	return m.selectsChartOnly(p.PodSelector)
}

// kubedbPeers are KubeDB's Milvus pods and the provisioner pods.
func (m netPolMatcher) kubedbPeers(name, policyNS string) []netv1.NetworkPolicyPeer {
	p := netv1.NetworkPolicyPeer{PodSelector: &metav1.LabelSelector{MatchLabels: kubedbPodLabels(name)}}
	if policyNS != m.ns {
		p.NamespaceSelector = &metav1.LabelSelector{MatchLabels: map[string]string{labelNamespaceName: m.ns}}
	}
	out := make([]netv1.NetworkPolicyPeer, 0, 1+len(m.operatorNS))
	out = append(out, p)
	for _, ns := range m.operatorNS {
		out = append(out, netv1.NetworkPolicyPeer{
			PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/name": provisionerName}},
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{labelNamespaceName: ns}},
		})
	}
	return out
}

// withKubeDBPeers adds a KubeDB peer next to every chart-only peer.
func (m netPolMatcher) withKubeDBPeers(peers []netv1.NetworkPolicyPeer, name, policyNS string) []netv1.NetworkPolicyPeer {
	out := append([]netv1.NetworkPolicyPeer(nil), peers...)
	for _, p := range peers {
		if m.peerChartOnly(p, policyNS) {
			return append(out, m.kubedbPeers(name, policyNS)...)
		}
	}
	return out
}

func (m netPolMatcher) hasChartPeer(peers []netv1.NetworkPolicyPeer, policyNS string) bool {
	for _, p := range peers {
		if m.peerChartOnly(p, policyNS) {
			return true
		}
	}
	return false
}

// companionPolicies returns the NetworkPolicies that give KubeDB's pods the
// access a policy gives the chart's pods. NetworkPolicies add up, so the
// originals stay as they are:
//   - for a policy that selects the chart's pods, the same rules for KubeDB's pods;
//   - for a policy that lets the chart's pods in or out (etcd, other roles), the
//     same ports for KubeDB's pods.
func (m netPolMatcher) companionPolicies(np netv1.NetworkPolicy, name, release string) []*netv1.NetworkPolicy {
	var out []*netv1.NetworkPolicy
	meta := func(ns, n string) metav1.ObjectMeta {
		return metav1.ObjectMeta{
			Name: truncateName(n), Namespace: ns,
			Labels:      map[string]string{LabelRelease: release},
			Annotations: map[string]string{"adopt.kubedb.com/source": np.Namespace + "/" + np.Name},
		}
	}
	tm := metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy"}

	if np.Namespace == m.ns && m.selectsChartOnly(&np.Spec.PodSelector) {
		cp := &netv1.NetworkPolicy{TypeMeta: tm, ObjectMeta: meta(m.ns, name+"-"+np.Name)}
		cp.Spec.PodSelector = metav1.LabelSelector{MatchLabels: kubedbPodLabels(name)}
		cp.Spec.PolicyTypes = np.Spec.PolicyTypes
		for _, r := range np.Spec.Ingress {
			r = *r.DeepCopy()
			r.From = m.withKubeDBPeers(r.From, name, np.Namespace)
			cp.Spec.Ingress = append(cp.Spec.Ingress, r)
		}
		for _, r := range np.Spec.Egress {
			r = *r.DeepCopy()
			r.To = m.withKubeDBPeers(r.To, name, np.Namespace)
			cp.Spec.Egress = append(cp.Spec.Egress, r)
		}
		out = append(out, cp)
	}

	peer := &netv1.NetworkPolicy{TypeMeta: tm, ObjectMeta: meta(np.Namespace, np.Name+"-"+name)}
	peer.Spec.PodSelector = *np.Spec.PodSelector.DeepCopy()
	for _, r := range np.Spec.Ingress {
		if m.hasChartPeer(r.From, np.Namespace) {
			peer.Spec.Ingress = append(peer.Spec.Ingress, netv1.NetworkPolicyIngressRule{
				From: m.kubedbPeers(name, np.Namespace), Ports: r.Ports,
			})
		}
	}
	for _, r := range np.Spec.Egress {
		if m.hasChartPeer(r.To, np.Namespace) {
			peer.Spec.Egress = append(peer.Spec.Egress, netv1.NetworkPolicyEgressRule{
				To: m.kubedbPeers(name, np.Namespace), Ports: r.Ports,
			})
		}
	}
	if len(peer.Spec.Ingress) > 0 {
		peer.Spec.PolicyTypes = append(peer.Spec.PolicyTypes, netv1.PolicyTypeIngress)
	}
	if len(peer.Spec.Egress) > 0 {
		peer.Spec.PolicyTypes = append(peer.Spec.PolicyTypes, netv1.PolicyTypeEgress)
	}
	if len(peer.Spec.PolicyTypes) > 0 {
		out = append(out, peer)
	}
	return out
}

func truncateName(n string) string {
	if len(n) > 253 {
		return n[:253]
	}
	return n
}

// planNetworkPolicies finds the NetworkPolicies that would cut KubeDB's pods
// off (they allow the chart's pods by label) and renders companions for them.
func (c *cluster) planNetworkPolicies(ctx context.Context, src *Source, name, release string, fs *findings) ([]*netv1.NetworkPolicy, error) {
	list, err := c.kube.NetworkingV1().NetworkPolicies(core.NamespaceAll).List(ctx, metav1.ListOptions{})
	if kerr.IsForbidden(err) {
		fs.warnf("cannot list NetworkPolicies in all namespaces; only namespace %s is checked (a policy elsewhere, for example around etcd, may block KubeDB's pods)", c.ns)
		list, err = c.kube.NetworkingV1().NetworkPolicies(c.ns).List(ctx, metav1.ListOptions{})
	}
	if err != nil {
		return nil, fmt.Errorf("failed to list NetworkPolicies: %w", err)
	}
	var nsLabels map[string]string
	if ns, err := c.kube.CoreV1().Namespaces().Get(ctx, c.ns, metav1.GetOptions{}); err == nil {
		nsLabels = ns.Labels
	}
	m := newNetPolMatcher(c.ns, nsLabels, name, src)
	if pods, err := c.kube.CoreV1().Pods(core.NamespaceAll).List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=" + provisionerName}); err == nil {
		seen := map[string]bool{}
		for _, p := range pods.Items {
			if !seen[p.Namespace] {
				seen[p.Namespace] = true
				m.operatorNS = append(m.operatorNS, p.Namespace)
			}
		}
	}
	if len(m.operatorNS) == 0 {
		fs.warnf("cannot find the KubeDB provisioner pods; the NetworkPolicies run creates do not admit the operator, whose checks reach etcd and the proxies")
	}
	var out []*netv1.NetworkPolicy
	for _, np := range list.Items {
		if np.Labels[LabelRelease] != "" {
			continue // a companion of an earlier run
		}
		comp := m.companionPolicies(np, name, release)
		for _, p := range comp {
			fs.infof("NetworkPolicy %s/%s allows the chart's pods by label; run creates NetworkPolicy %s/%s that gives KubeDB's pods the same access", np.Namespace, np.Name, p.Namespace, p.Name)
		}
		out = append(out, comp...)
	}
	return out, nil
}

// createNetworkPolicies creates the companion policies, keeping any that exist.
func (c *cluster) createNetworkPolicies(ctx context.Context, nps []*netv1.NetworkPolicy) error {
	for _, np := range nps {
		_, err := c.kube.NetworkingV1().NetworkPolicies(np.Namespace).Create(ctx, np, metav1.CreateOptions{})
		switch {
		case kerr.IsAlreadyExists(err):
			c.logf("NetworkPolicy %s/%s exists; using it", np.Namespace, np.Name)
		case err != nil:
			return fmt.Errorf("failed to create NetworkPolicy %s/%s: %w", np.Namespace, np.Name, err)
		default:
			c.logf("created NetworkPolicy %s/%s", np.Namespace, np.Name)
		}
	}
	return nil
}

// deleteNetworkPolicies removes the companion policies of an adoption.
func (c *cluster) deleteNetworkPolicies(ctx context.Context, release string) error {
	list, err := c.kube.NetworkingV1().NetworkPolicies(core.NamespaceAll).List(ctx, metav1.ListOptions{LabelSelector: LabelRelease + "=" + release})
	if kerr.IsForbidden(err) {
		list, err = c.kube.NetworkingV1().NetworkPolicies(c.ns).List(ctx, metav1.ListOptions{LabelSelector: LabelRelease + "=" + release})
	}
	if err != nil {
		return err
	}
	for _, np := range list.Items {
		if err := c.kube.NetworkingV1().NetworkPolicies(np.Namespace).Delete(ctx, np.Name, metav1.DeleteOptions{}); err != nil && !kerr.IsNotFound(err) {
			return err
		}
		c.logf("deleted NetworkPolicy %s/%s (created by the adoption)", np.Namespace, np.Name)
	}
	return nil
}
