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

package v1

import (
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	meta_util "kmodules.xyz/client-go/meta"
)

// MySQLDCDRSpec holds the cross data center disaster recovery (DC-DR) options of a distributed
// MySQL.
type MySQLDCDRSpec struct {
	// BestEffortCrossDCLagTransactions is the largest number of transactions (GTIDs) a passive data
	// center may be behind the active one for an automatic failover to be allowed.
	// +optional
	BestEffortCrossDCLagTransactions *int64 `json:"bestEffortCrossDCLagTransactions,omitempty"`

	// ChannelRetryCount is SOURCE_RETRY_COUNT of the cross-DC replication channel.
	// +optional
	ChannelRetryCount *int32 `json:"channelRetryCount,omitempty"`

	// ChannelConnectRetrySeconds is SOURCE_CONNECT_RETRY of the cross-DC replication channel.
	// +optional
	ChannelConnectRetrySeconds *int32 `json:"channelConnectRetrySeconds,omitempty"`
}

// MySQLDRPhase is the cross data center DR phase of a distributed MySQL.
//
// Deprecated: use DRPhase.
type MySQLDRPhase = DRPhase

const (
	MySQLDRPhaseSteady      = DRPhaseSteady
	MySQLDRPhaseFailingOver = DRPhaseFailingOver
	MySQLDRPhaseFailingBack = DRPhaseFailingBack
	MySQLDRPhaseDegraded    = DRPhaseDegraded
)

// MySQLDisasterRecoveryStatus reports the per data center DC-DR view of a distributed MySQL.
//
// Protected reports whether at least one Member data center other than the active one has its
// replication channel running (IO and SQL threads ON) within the lag budget, as of a fresh
// observation.
type MySQLDisasterRecoveryStatus struct {
	DisasterRecoveryCommonStatus `json:",inline"`

	// DataCenters is the per data center view, one entry per Member DC.
	// +optional
	DataCenters []MySQLDCStatus `json:"dataCenters,omitempty"`
}

// MySQLDCStatus is one data center's local view inside a distributed MySQL.
type MySQLDCStatus struct {
	// ClusterName is the data center, named by its OCM managed cluster (the same clusterName used in
	// the PlacementPolicy distributionRule).
	ClusterName string `json:"clusterName"`

	// Role is Member or Arbiter.
	// +optional
	Role string `json:"role,omitempty"`

	// Primary is this DC's Group Replication primary pod.
	// +optional
	Primary string `json:"primary,omitempty"`

	// Writable is true when this DC's primary has super_read_only=OFF.
	// +optional
	Writable bool `json:"writable,omitempty"`

	// WritableObservedAt is when Writable was last established by probing the primary.
	// +optional
	WritableObservedAt *metav1.Time `json:"writableObservedAt,omitempty"`

	// OnlineMembers is the number of ONLINE members of this DC's group.
	// +optional
	OnlineMembers *int32 `json:"onlineMembers,omitempty"`

	// ChannelState is the state of the cross-DC replication channel on this DC's primary: "Running"
	// (IO and SQL threads ON), "Stopped", "Connecting", "Error" or "None" (the active DC has no
	// channel).
	// +optional
	ChannelState string `json:"channelState,omitempty"`

	// NotReadyPods names the pods in this data center that are not participating.
	// +optional
	NotReadyPods []string `json:"notReadyPods,omitempty"`

	// GTIDLag is this DC's cross-DC lag behind the active DC, in transactions.
	// +optional
	GTIDLag *int64 `json:"gtidLag,omitempty"`

	// LagObservedAt is when GTIDLag was last measured.
	// +optional
	LagObservedAt *metav1.Time `json:"lagObservedAt,omitempty"`
}

// MySQLWritableObservationTTL is how long a MySQLDCStatus.WritableObservedAt stamp stays usable as
// evidence; past it the DC is treated as having no confirmed writable primary.
const MySQLWritableObservationTTL = 5 * time.Minute

// WritablePrimaryConfirmed reports whether this data center is positively observed, recently, to
// hold a writable primary.
func (d *MySQLDCStatus) WritablePrimaryConfirmed(now time.Time) bool {
	if d == nil || !d.Writable || d.Primary == "" || d.WritableObservedAt == nil {
		return false
	}
	return now.Sub(d.WritableObservedAt.Time) <= MySQLWritableObservationTTL
}

// IsDCDRDistributed reports whether this MySQL is a cross data center disaster recovery deployment:
// a distributed database explicitly opted in with the DC-DR annotation.
func (m MySQL) IsDCDRDistributed() bool {
	return m.Spec.Distributed && m.Annotations[DCDREnabledAnnotation] == "true"
}

// PetSetNameForDC is the name of the PetSet that runs the group of data center dc.
func (m MySQL) PetSetNameForDC(dc string) string {
	return meta_util.NameWithSuffix(m.OffshootName(), dc)
}

// GoverningServiceNameForDC is the headless Service of the PetSet of data center dc.
func (m MySQL) GoverningServiceNameForDC(dc string) string {
	return meta_util.NameWithSuffix(m.PetSetNameForDC(dc), "pods")
}

// PrimaryServiceNameForDC selects only the Group Replication primary of data center dc.
func (m MySQL) PrimaryServiceNameForDC(dc string) string {
	return m.PetSetNameForDC(dc)
}

// ServerIDOffsetForDC is added to the pod ordinal based server_id so that the PetSets of two data
// centers never collide.
func ServerIDOffsetForDC(dcIndex int) int {
	return 100 * dcIndex
}

// ValidateDCDR checks the DC-DR specific constraints of the spec.
func (m MySQL) ValidateDCDR(dataCenters []string) error {
	if !m.IsDCDRDistributed() {
		return nil
	}
	if m.Spec.Topology == nil || m.Spec.Topology.Mode == nil || *m.Spec.Topology.Mode != MySQLModeGroupReplication {
		return fmt.Errorf("DC-DR requires spec.topology.mode=%s", MySQLModeGroupReplication)
	}
	if m.Spec.Topology.Group != nil && m.Spec.Topology.Group.Mode != nil && *m.Spec.Topology.Group.Mode != MySQLGroupModeSinglePrimary {
		return fmt.Errorf("DC-DR requires spec.topology.group.mode=%s", MySQLGroupModeSinglePrimary)
	}
	if ppp := m.Spec.PodTemplate.Spec.PodPlacementPolicy; ppp == nil || ppp.Name == "" {
		return fmt.Errorf("DC-DR requires spec.podTemplate.spec.podPlacementPolicy")
	}
	seen := map[string]bool{}
	for _, dc := range dataCenters {
		if seen[dc] {
			return fmt.Errorf("data center %q is listed twice in the placement", dc)
		}
		seen[dc] = true
	}
	if len(dataCenters) < 2 {
		return fmt.Errorf("DC-DR needs at least 2 member data centers, got %d", len(dataCenters))
	}
	return nil
}

// MySQLDCDRDataCenter is a Member data center of a DC-DR placement and the database ordinals
// (PlacementPolicy replicaIndices) it holds.
// +k8s:deepcopy-gen=false
// +k8s:openapi-gen=false
type MySQLDCDRDataCenter struct {
	Name     string
	Ordinals []int32
}

// MySQLDCDRGroupSizes returns the Group Replication group size of every Member data center for a
// database of `replicas` members.
func MySQLDCDRGroupSizes(dataCenters []MySQLDCDRDataCenter, replicas int32) (map[string]int32, error) {
	owner := map[int32]string{}
	sizes := map[string]int32{}
	for _, dc := range dataCenters {
		sizes[dc.Name] += 0
		for _, o := range dc.Ordinals {
			if prev, ok := owner[o]; ok {
				return nil, fmt.Errorf("replica index %d is placed in both %q and %q", o, prev, dc.Name)
			}
			owner[o] = dc.Name
			if o < replicas {
				sizes[dc.Name]++
			}
		}
	}
	for o := int32(0); o < replicas; o++ {
		if _, ok := owner[o]; !ok {
			return nil, fmt.Errorf("replica index %d (of spec.replicas=%d) is not placed in any data center", o, replicas)
		}
	}
	return sizes, nil
}

// ValidateDCDRGroupSizes checks the per data center group sizes: each Member data center runs a
// group of 1 (a DR data center without HA, scaled up later) or of 3 to MySQLMaxGroupMembers
// members, and at least one data center has a highly available group of 3 or more.
func ValidateDCDRGroupSizes(sizes map[string]int32) error {
	ha := false
	for dc, n := range sizes {
		switch {
		case n == 0:
			return fmt.Errorf("data center %q has no member below spec.replicas", dc)
		case n == 2:
			return fmt.Errorf("data center %q would have 2 members: a group of 2 has no fault tolerance, use 1 or 3 to %d", dc, mysqlMaxGroupMembers)
		case n > mysqlMaxGroupMembers:
			return fmt.Errorf("data center %q would have %d members, the most a group can have is %d", dc, n, mysqlMaxGroupMembers)
		}
		if n >= 3 {
			ha = true
		}
	}
	if !ha {
		return fmt.Errorf("at least one data center needs a group of 3 or more members")
	}
	return nil
}

// DCDRScaledPlacement returns a placement and spec.replicas that set the size of the data centers in
// targets; the others keep their size. The placement still gives every data center its current size
// at the current replicas, so it can be applied before spec.replicas changes. A request scales in one
// direction only. Indices are renumbered; a per data center PetSet uses local ordinals, so no pod
// changes identity.
func DCDRScaledPlacement(placed []MySQLDCDRDataCenter, replicas int32, targets map[string]int32) ([]MySQLDCDRDataCenter, int32, error) {
	sizes, err := MySQLDCDRGroupSizes(placed, replicas)
	if err != nil {
		return nil, 0, err
	}
	for dc := range targets {
		if _, ok := sizes[dc]; !ok {
			return nil, 0, fmt.Errorf("%q is not a Member data center of the placement", dc)
		}
	}
	want := map[string]int32{}
	grow, shrink := false, false
	var total int32
	for _, dc := range placed {
		n := sizes[dc.Name]
		if t, ok := targets[dc.Name]; ok {
			n = t
		}
		want[dc.Name] = n
		total += n
		grow = grow || n > sizes[dc.Name]
		shrink = shrink || n < sizes[dc.Name]
	}
	if grow && shrink {
		return nil, 0, fmt.Errorf("scale data centers up and down in separate requests")
	}
	// the indices below the smaller total hold the smaller size of every data center, the ones above
	// it the difference
	out := make([]MySQLDCDRDataCenter, len(placed))
	var next int32
	for i, dc := range placed {
		out[i].Name = dc.Name
		for n := min(sizes[dc.Name], want[dc.Name]); n > 0; n-- {
			out[i].Ordinals = append(out[i].Ordinals, next)
			next++
		}
	}
	for i, dc := range placed {
		for n := max(sizes[dc.Name], want[dc.Name]) - min(sizes[dc.Name], want[dc.Name]); n > 0; n-- {
			out[i].Ordinals = append(out[i].Ordinals, next)
			next++
		}
	}
	return out, total, nil
}

// mysqlMaxGroupMembers is the largest Group Replication group (kubedb.MySQLMaxGroupMembers).
const mysqlMaxGroupMembers = 9
