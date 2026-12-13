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

	autoscaling "k8s.io/api/autoscaling/v2"
	kerr "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// HPARecord is a HorizontalPodAutoscaler of a chart workload, removed for the
// handover so it does not start the chart's pods again; a rollback recreates it.
type HPARecord struct {
	Name        string                                  `json:"name"`
	Labels      map[string]string                       `json:"labels,omitempty"`
	Annotations map[string]string                       `json:"annotations,omitempty"`
	Spec        autoscaling.HorizontalPodAutoscalerSpec `json:"spec"`
}

// unitHPAs returns the HorizontalPodAutoscalers that scale a chart workload.
func (c *cluster) unitHPAs(ctx context.Context, units []Unit) ([]autoscaling.HorizontalPodAutoscaler, error) {
	list, err := c.kube.AutoscalingV2().HorizontalPodAutoscalers(c.ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to list HorizontalPodAutoscalers: %w", err)
	}
	var out []autoscaling.HorizontalPodAutoscaler
	for _, h := range list.Items {
		if hpaTargets(h, units) {
			out = append(out, h)
		}
	}
	return out, nil
}

func hpaTargets(h autoscaling.HorizontalPodAutoscaler, units []Unit) bool {
	ref := h.Spec.ScaleTargetRef
	for _, u := range units {
		if ref.Kind == u.Kind && ref.Name == u.Name {
			return true
		}
	}
	return false
}

// planHPAs reports the autoscalers run removes.
func (c *cluster) planHPAs(ctx context.Context, src *Source, fs *findings) error {
	hs, err := c.unitHPAs(ctx, src.Units)
	if err != nil {
		return err
	}
	for _, h := range hs {
		minR := int32(1)
		if h.Spec.MinReplicas != nil {
			minR = *h.Spec.MinReplicas
		}
		fs.warnf("HorizontalPodAutoscaler %s scales %s %s (%d-%d replicas); it would start the chart's pods again, so run deletes it before any pod moves and rollback recreates it. KubeDB runs that role at a fixed replica count (today's)",
			h.Name, h.Spec.ScaleTargetRef.Kind, h.Spec.ScaleTargetRef.Name, minR, h.Spec.MaxReplicas)
	}
	return nil
}

// removeHPAs records and deletes the autoscalers of the chart workloads. The
// record is saved before the delete, so a stopped run loses nothing.
func (c *cluster) removeHPAs(ctx context.Context, st *State) error {
	hs, err := c.unitHPAs(ctx, st.Units)
	if err != nil {
		return err
	}
	if len(hs) == 0 {
		return nil
	}
	for _, h := range hs {
		if !st.hasHPA(h.Name) {
			st.RemovedHPAs = append(st.RemovedHPAs, HPARecord{Name: h.Name, Labels: h.Labels, Annotations: h.Annotations, Spec: h.Spec})
		}
	}
	if err := c.saveState(ctx, st); err != nil {
		return err
	}
	for _, h := range hs {
		if err := c.kube.AutoscalingV2().HorizontalPodAutoscalers(c.ns).Delete(ctx, h.Name, metav1.DeleteOptions{}); err != nil && !kerr.IsNotFound(err) {
			return fmt.Errorf("failed to delete HorizontalPodAutoscaler %s: %w", h.Name, err)
		}
		c.logf("deleted HorizontalPodAutoscaler %s (scaled %s %s; rollback recreates it)", h.Name, h.Spec.ScaleTargetRef.Kind, h.Spec.ScaleTargetRef.Name)
	}
	return nil
}

// restoreHPAs recreates the autoscalers once the chart serves again.
func (c *cluster) restoreHPAs(ctx context.Context, st *State) error {
	for _, r := range st.RemovedHPAs {
		h := &autoscaling.HorizontalPodAutoscaler{
			ObjectMeta: metav1.ObjectMeta{Name: r.Name, Namespace: c.ns, Labels: r.Labels, Annotations: r.Annotations},
			Spec:       r.Spec,
		}
		if _, err := c.kube.AutoscalingV2().HorizontalPodAutoscalers(c.ns).Create(ctx, h, metav1.CreateOptions{}); err != nil && !kerr.IsAlreadyExists(err) {
			return fmt.Errorf("failed to recreate HorizontalPodAutoscaler %s: %w", r.Name, err)
		}
		c.logf("recreated HorizontalPodAutoscaler %s", r.Name)
	}
	st.RemovedHPAs = nil
	return nil
}

func (s *State) hasHPA(name string) bool {
	for _, r := range s.RemovedHPAs {
		if r.Name == name {
			return true
		}
	}
	return false
}
