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

// MariaDBDCDRSpec holds the cross data center disaster recovery (DC-DR) options of a distributed
// MariaDB Galera cluster.
type MariaDBDCDRSpec struct {
	// BestEffortCrossDCLagTransactions is the largest number of transactions a passive data center may
	// be behind the active one for an automatic failover to be allowed.
	// +optional
	BestEffortCrossDCLagTransactions *int64 `json:"bestEffortCrossDCLagTransactions,omitempty"`

	// ChannelConnectRetrySeconds is MASTER_CONNECT_RETRY of the cross-DC replication channel.
	// +optional
	ChannelConnectRetrySeconds *int32 `json:"channelConnectRetrySeconds,omitempty"`
}

// MariaDBDRPhase is the cross data center DR phase of a distributed MariaDB.
//
// Deprecated: use DRPhase.
type MariaDBDRPhase = DRPhase

const (
	MariaDBDRPhaseSteady      = DRPhaseSteady
	MariaDBDRPhaseFailingOver = DRPhaseFailingOver
	MariaDBDRPhaseFailingBack = DRPhaseFailingBack
	MariaDBDRPhaseDegraded    = DRPhaseDegraded
)

// MariaDBDisasterRecoveryStatus reports the per data center DC-DR view of a distributed MariaDB.
//
// Protected reports whether at least one Member data center other than the active one has its
// replication channel running (IO and SQL threads ON) within the lag budget, as of a fresh
// observation.
type MariaDBDisasterRecoveryStatus struct {
	DisasterRecoveryCommonStatus `json:",inline"`

	// DataCenters is the per data center view, one entry per Member DC.
	// +optional
	DataCenters []MariaDBDCStatus `json:"dataCenters,omitempty"`
}

// MariaDBDCStatus is one data center's local view inside a distributed MariaDB.
type MariaDBDCStatus struct {
	// ClusterName is the data center, named by its OCM managed cluster (the same clusterName used in
	// the PlacementPolicy distributionRule).
	ClusterName string `json:"clusterName"`

	// Role is Member or Arbiter.
	// +optional
	Role string `json:"role,omitempty"`

	// ChannelHolder is the node of this data center that runs the cross-DC channel.
	// +optional
	ChannelHolder string `json:"channelHolder,omitempty"`

	// Source is the node of the active data center the channel pulls from.
	// +optional
	Source string `json:"source,omitempty"`

	// Writable is true when the nodes of this data center have read_only=OFF.
	// +optional
	Writable bool `json:"writable,omitempty"`

	// WritableObservedAt is when Writable was last established by probing the nodes.
	// +optional
	WritableObservedAt *metav1.Time `json:"writableObservedAt,omitempty"`

	// SyncedNodes is the number of nodes of this data center that are Synced members of its Primary
	// Galera component.
	// +optional
	SyncedNodes *int32 `json:"syncedNodes,omitempty"`

	// ChannelState is the state of the cross-DC replication channel on the channel holder: "Running"
	// (IO and SQL threads ON), "Stopped", "Connecting", "Error" or "None" (the active DC has no
	// channel).
	// +optional
	ChannelState string `json:"channelState,omitempty"`

	// NotReadyPods names the pods in this data center that are not Synced.
	// +optional
	NotReadyPods []string `json:"notReadyPods,omitempty"`

	// GTIDLag is this DC's cross-DC lag behind the active DC, in transactions of the active DC's GTID
	// domain.
	// +optional
	GTIDLag *int64 `json:"gtidLag,omitempty"`

	// LagObservedAt is when GTIDLag was last measured.
	// +optional
	LagObservedAt *metav1.Time `json:"lagObservedAt,omitempty"`
}

// MariaDBWritableObservationTTL is how long a MariaDBDCStatus.WritableObservedAt stamp stays usable
// as evidence; past it the DC is treated as having no confirmed writable cluster.
const MariaDBWritableObservationTTL = 5 * time.Minute

// WritableConfirmed reports whether this data center is positively observed, recently, to be
// writable.
func (d *MariaDBDCStatus) WritableConfirmed(now time.Time) bool {
	if d == nil || !d.Writable || d.WritableObservedAt == nil {
		return false
	}
	return now.Sub(d.WritableObservedAt.Time) <= MariaDBWritableObservationTTL
}

// IsDCDRDistributed reports whether this MariaDB is a cross data center disaster recovery
// deployment: a distributed database explicitly opted in with the DC-DR annotation.
func (m MariaDB) IsDCDRDistributed() bool {
	return m.Spec.Distributed && m.Annotations[DCDREnabledAnnotation] == "true"
}

// PetSetNameForDC is the name of the PetSet that runs the Galera cluster of data center dc.
func (m MariaDB) PetSetNameForDC(dc string) string {
	return meta_util.NameWithSuffix(m.OffshootName(), dc)
}

// GoverningServiceNameForDC is the headless Service of the PetSet of data center dc.
func (m MariaDB) GoverningServiceNameForDC(dc string) string {
	return meta_util.NameWithSuffix(m.PetSetNameForDC(dc), "pods")
}

// PrimaryServiceNameForDC selects the writable nodes of data center dc.
func (m MariaDB) PrimaryServiceNameForDC(dc string) string {
	return m.PetSetNameForDC(dc)
}

// GaleraClusterNameForDC is wsrep_cluster_name of data center dc, so the Galera clusters of two
// data centers can never join each other.
func (m MariaDB) GaleraClusterNameForDC(dc string) string {
	return m.PetSetNameForDC(dc)
}

// MariaDBServerIDForDC is server_id of every node of the data center at position dcIndex in the
// placement.
func MariaDBServerIDForDC(dcIndex int) int {
	return 100 * (dcIndex + 1)
}

// MariaDBGTIDDomainIDForDC is the initial wsrep_gtid_domain_id of the data center at position
// dcIndex.
func MariaDBGTIDDomainIDForDC(dcIndex int) int {
	return 10 * (dcIndex + 1)
}

// ValidateDCDR checks the DC-DR specific constraints of the spec.
func (m MariaDB) ValidateDCDR(dataCenters []string, replicas []int32) error {
	if !m.IsDCDRDistributed() {
		return nil
	}
	if !m.IsGaleraCluster() {
		return fmt.Errorf("DC-DR requires spec.topology.mode=%s", MariaDBModeGaleraCluster)
	}
	if ppp := m.Spec.PodTemplate.Spec.PodPlacementPolicy; ppp == nil || ppp.Name == "" {
		return fmt.Errorf("DC-DR requires spec.podTemplate.spec.podPlacementPolicy")
	}
	if len(dataCenters) != len(replicas) {
		return fmt.Errorf("got %d data centers but %d replica counts", len(dataCenters), len(replicas))
	}
	seen := map[string]bool{}
	ha := false
	for i, dc := range dataCenters {
		if seen[dc] {
			return fmt.Errorf("data center %q is listed twice in the placement", dc)
		}
		seen[dc] = true
		// A Galera cluster keeps quorum only with an odd number of nodes, and a lone node of a 3-node
		// cluster is non-Primary, so a highly available data center needs 3, 5, 7 or 9 nodes.
		n := replicas[i]
		if n != 1 && (n < 3 || n > 9 || n%2 == 0) {
			return fmt.Errorf("data center %q: DC-DR needs 1 or an odd number of 3 to 9 Galera nodes per data center, got %d", dc, n)
		}
		if n >= 3 {
			ha = true
		}
	}
	if len(dataCenters) < 2 {
		return fmt.Errorf("DC-DR needs at least 2 member data centers, got %d", len(dataCenters))
	}
	if !ha {
		return fmt.Errorf("DC-DR needs at least one data center with 3 or more Galera nodes")
	}
	return nil
}

// MariaDBDCDRNodeCounts returns the Galera cluster size of every Member data center for a database
// of `replicas` nodes: the number of its PlacementPolicy ordinals below replicas.
func MariaDBDCDRNodeCounts(dataCenters []MySQLDCDRDataCenter, replicas int32) (names []string, counts []int32, err error) {
	sizes, err := MySQLDCDRGroupSizes(dataCenters, replicas)
	if err != nil {
		return nil, nil, err
	}
	for _, dc := range dataCenters {
		names = append(names, dc.Name)
		counts = append(counts, sizes[dc.Name])
	}
	return names, counts, nil
}
