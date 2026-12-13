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
	"testing"

	autoscaling "k8s.io/api/autoscaling/v2"
	core "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func netpolSource() *Source {
	chart := map[string]string{"app.kubernetes.io/name": "milvus-gpu", "app.kubernetes.io/instance": "rel"}
	src := &Source{Templates: map[string]core.PodTemplateSpec{}}
	for _, r := range []string{roleProxy, roleMixCoord} {
		u := Unit{Role: r, Kind: "Deployment", Name: "rel-milvus-gpu-" + r}
		l := map[string]string{"app.kubernetes.io/component": r}
		for k, v := range chart {
			l[k] = v
		}
		src.Units = append(src.Units, u)
		src.Templates[u.key()] = core.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: l}}
	}
	return src
}

func TestCompanionPolicies(t *testing.T) {
	m := newNetPolMatcher("ns", nil, "db", netpolSource())
	m.operatorNS = []string{"kubedb"}
	port := intstr.FromInt32(2379)
	milvusPeer := netv1.NetworkPolicyPeer{PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/name": "milvus-gpu"}}}

	// etcd's policy: only the chart's Milvus pods may connect on 2379.
	etcd := netv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "etcd", Namespace: "ns"},
		Spec: netv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/name": "etcd"}},
			Ingress:     []netv1.NetworkPolicyIngressRule{{From: []netv1.NetworkPolicyPeer{milvusPeer}, Ports: []netv1.NetworkPolicyPort{{Port: &port}}}},
			PolicyTypes: []netv1.PolicyType{netv1.PolicyTypeIngress},
		},
	}
	out := m.companionPolicies(etcd, "db", "rel")
	if len(out) != 1 {
		t.Fatalf("etcd: want one companion, got %d", len(out))
	}
	p := out[0]
	if p.Name != "etcd-db" || p.Labels[LabelRelease] != "rel" || p.Spec.PodSelector.MatchLabels["app.kubernetes.io/name"] != "etcd" {
		t.Fatalf("etcd companion: %+v", p.ObjectMeta)
	}
	if len(p.Spec.Ingress) != 1 || p.Spec.Ingress[0].Ports[0].Port.IntVal != 2379 || len(p.Spec.Ingress[0].From) != 2 ||
		p.Spec.Ingress[0].From[1].NamespaceSelector.MatchLabels[labelNamespaceName] != "kubedb" ||
		!labels.SelectorFromSet(p.Spec.Ingress[0].From[0].PodSelector.MatchLabels).Matches(labels.Set(kubedbPodLabels("db"))) {
		t.Fatalf("etcd companion rule: %+v", p.Spec.Ingress)
	}

	// The chart's own policy: Milvus pods talk to each other and to etcd.
	own := netv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "milvus", Namespace: "ns"},
		Spec: netv1.NetworkPolicySpec{
			PodSelector: *milvusPeer.PodSelector,
			Ingress:     []netv1.NetworkPolicyIngressRule{{From: []netv1.NetworkPolicyPeer{milvusPeer}}, {Ports: []netv1.NetworkPolicyPort{{Port: &port}}}},
			PolicyTypes: []netv1.PolicyType{netv1.PolicyTypeIngress},
		},
	}
	out = m.companionPolicies(own, "db", "rel")
	if len(out) != 2 {
		t.Fatalf("own policy: want a copy for KubeDB pods and a peer policy, got %d", len(out))
	}
	cp := out[0]
	if cp.Name != "db-milvus" || cp.Spec.PodSelector.MatchLabels[labelInstance] != "db" || len(cp.Spec.Ingress) != 2 || len(cp.Spec.Ingress[0].From) != 3 {
		t.Fatalf("copy: %+v", cp.Spec)
	}
	if peer := out[1]; peer.Name != "milvus-db" || len(peer.Spec.Ingress) != 1 {
		t.Fatalf("peer: %+v", peer.Spec)
	}

	// A policy for unrelated pods, or one that admits every pod, needs nothing.
	other := netv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "ns"},
		Spec: netv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
			Ingress:     []netv1.NetworkPolicyIngressRule{{From: []netv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{}}}}},
		},
	}
	if out := m.companionPolicies(other, "db", "rel"); len(out) != 0 {
		t.Fatalf("unrelated: %d", len(out))
	}

	// A peer in another namespace gets a namespace selector for the Milvus one.
	etcd.Namespace = "etcd"
	milvusPeer.NamespaceSelector = &metav1.LabelSelector{MatchLabels: map[string]string{labelNamespaceName: "ns"}}
	etcd.Spec.Ingress[0].From = []netv1.NetworkPolicyPeer{milvusPeer}
	out = m.companionPolicies(etcd, "db", "rel")
	if len(out) != 1 || out[0].Namespace != "etcd" || out[0].Spec.Ingress[0].From[0].NamespaceSelector.MatchLabels[labelNamespaceName] != "ns" {
		t.Fatalf("cross namespace: %+v", out)
	}
}

func TestHPATargets(t *testing.T) {
	units := netpolSource().Units
	h := autoscaling.HorizontalPodAutoscaler{Spec: autoscaling.HorizontalPodAutoscalerSpec{
		ScaleTargetRef: autoscaling.CrossVersionObjectReference{Kind: "Deployment", Name: "rel-milvus-gpu-proxy"},
	}}
	if !hpaTargets(h, units) {
		t.Fatal("proxy HPA not found")
	}
	h.Spec.ScaleTargetRef.Name = "attu"
	if hpaTargets(h, units) {
		t.Fatal("unrelated HPA matched")
	}
}

func TestServiceAccountOf(t *testing.T) {
	if serviceAccountOf(core.PodTemplateSpec{}) != "default" {
		t.Fatal("empty means default")
	}
	src := netpolSource()
	if chartServiceAccount(src) != "default" {
		t.Fatal("shared default")
	}
	tp := src.Templates[roleProxy]
	tp.Spec.ServiceAccountName = "proxy-sa"
	src.Templates[roleProxy] = tp
	if chartServiceAccount(src) != "" {
		t.Fatal("different SAs are not shared")
	}
}

func TestQualifyEndpoint(t *testing.T) {
	svc := func(n string) bool { return n == "milvus-etcd-prod" }
	for in, want := range map[string]string{
		"https://milvus-etcd-prod-0.milvus-etcd-prod:2379":        "https://milvus-etcd-prod-0.milvus-etcd-prod.ns.svc:2379",
		"milvus-etcd-prod:2379":                                   "milvus-etcd-prod.ns.svc:2379",
		"https://etcd.example.com:2379":                           "https://etcd.example.com:2379",
		"https://10.0.0.1:2379":                                   "https://10.0.0.1:2379",
		"https://milvus-etcd-prod-0.milvus-etcd-prod.ns.svc:2379": "https://milvus-etcd-prod-0.milvus-etcd-prod.ns.svc:2379",
		"https://other.svc2:2379":                                 "https://other.svc2:2379",
	} {
		if got := qualifyEndpoint(in, "ns", svc); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}

func TestPrimaryServiceTemplate(t *testing.T) {
	svc := core.Service{
		ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{"metallb.universe.tf/address-pool": "p", "kubectl.kubernetes.io/last-applied-configuration": "{}"}},
		Spec: core.ServiceSpec{
			Type: core.ServiceTypeLoadBalancer, LoadBalancerIP: "10.0.0.5", ExternalTrafficPolicy: core.ServiceExternalTrafficPolicyLocal,
			Ports: []core.ServicePort{{Name: "grpc", Port: 19530, NodePort: 30901}, {Name: "metrics", Port: 9091, NodePort: 30978}, {Name: "x", Port: 1, NodePort: 30001}},
		},
	}
	tp := primaryServiceTemplate(svc)
	spec := tp["spec"].(map[string]any)
	if tp["alias"] != "primary" || spec["type"] != "LoadBalancer" || spec["loadBalancerIP"] != "10.0.0.5" || spec["externalTrafficPolicy"] != "Local" {
		t.Fatalf("%v", tp)
	}
	ports := spec["ports"].([]any)
	if len(ports) != 2 || ports[0].(map[string]any)["name"] != "proxy" || ports[0].(map[string]any)["nodePort"] != int64(30901) {
		t.Fatalf("ports %v", ports)
	}
	ann := tp["metadata"].(map[string]any)["annotations"].(map[string]any)
	if _, ok := ann["kubectl.kubernetes.io/last-applied-configuration"]; ok || ann["metallb.universe.tf/address-pool"] != "p" {
		t.Fatalf("annotations %v", ann)
	}
	if primaryServiceTemplate(core.Service{Spec: core.ServiceSpec{Type: core.ServiceTypeClusterIP}}) != nil {
		t.Fatal("plain ClusterIP needs no template")
	}
}
