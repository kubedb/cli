/*
Copyright AppsCode Inc. and Contributors

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v1

import (
	"fmt"
	"sort"

	"kubedb.dev/apimachinery/apis/kubedb"

	core "k8s.io/api/core/v1"
	meta_util "kmodules.xyz/client-go/meta"
	psapi "kubeops.dev/petset/apis/apps/v1"
)

// A distributed Redis runs one PetSet (per shard in Cluster mode) per data center (DC),
// and in Sentinel mode one Sentinel group per DC, all generated from the single Redis
// object on the hub. Exactly one DC is active (writable); every other DC replicates
// from it. In Standalone and Sentinel mode each DC is a self contained Redis whose
// leader replicates from the active master. In Cluster mode all DCs form one Redis
// Cluster: the active DC holds the master of every shard, and every other DC holds
// replicas of every shard.
//
// The operator builds each DC's PetSet from a "data center view" of the Redis: a deep
// copy that carries RedisDataCenterAnnotation, the DC's own replica count and its own
// PlacementPolicy. The name, selector and governing Service helpers are DC aware, so
// the regular PetSet builder produces per DC objects from a view unchanged.
const (
	// RedisDataCenterAnnotation marks an in memory data center view of a Redis or
	// RedisSentinel. It is never persisted on the API object.
	RedisDataCenterAnnotation = "dr.kubedb.com/data-center"

	// RedisDataCenterLabel is the label that names the data center of a pod. It is the
	// OCM managed cluster name, the same label the petset operator uses for the
	// ManifestWork cluster.
	RedisDataCenterLabel = "open-cluster-management.io/cluster-name"

	// RedisActiveDCAnnotation pins the active (writable) data center of a distributed
	// Redis. The operator writes it once, when it first picks the active DC; it only
	// changes through a DC switchover.
	RedisActiveDCAnnotation = "dr.kubedb.com/active-dc"

	// RedisDCStateMountPath is where the pods of a distributed Redis see the DC state
	// ConfigMap (see DCStateConfigMapName).
	RedisDCStateMountPath = "/var/run/kubedb/dc-state"
	// RedisDCStateVolumeName is the volume of the DC state ConfigMap.
	RedisDCStateVolumeName = "dc-state"
	// RedisDCStateKeyActiveDC holds the active data center.
	RedisDCStateKeyActiveDC = "activeDC"
	// RedisDCStateKeyPrimaryHost holds the slice wide host name of the active master.
	RedisDCStateKeyPrimaryHost = "primaryHost"
	// RedisDCStateKeyPrimaryPort holds the port of the active master.
	RedisDCStateKeyPrimaryPort = "primaryPort"
	// RedisDCStateKeyDRMarkerNamespace and RedisDCStateKeyDRMarkerName name the
	// dr-controlplane active DC marker ConfigMap on the spoke, set when the Redis
	// follows a primary-dc Lease (its PlacementPolicy has a failoverPolicy). The marker
	// is the Lease as the spoke's own agent sees it; redis-coordinator fences on it, so
	// a data center cut off from the coordination plane stops advertising a primary
	// even when the hub can not reach it.
	RedisDCStateKeyDRMarkerNamespace = "drMarkerNamespace"
	RedisDCStateKeyDRMarkerName      = "drMarkerName"

	// RedisSwitchoverToAnnotation requests a planned switchover of a distributed Redis
	// to a data center. Every Redis that follows the same primary-dc Lease moves with it,
	// so the operator copies the request to all of them, hands the Lease over once each
	// is ready in that data center, and removes the annotation from each once it is
	// active there. To cancel before the Lease moved, remove it from every one of them.
	// A FailoverGroup sets it on its members to follow the groups it depends on.
	RedisSwitchoverToAnnotation = "dr.kubedb.com/switchover-to"

	// RedisDCRoleActive and RedisDCRoleStandby are the roles in RedisDCStatus.
	RedisDCRoleActive  = "Active"
	RedisDCRoleStandby = "Standby"

	// Cross data center link states in RedisDCStatus.
	RedisDCLinkUp      = "up"
	RedisDCLinkDown    = "down"
	RedisDCLinkSyncing = "syncing"
)

// RedisDCGroup is one Member data center of a distributed Redis or RedisSentinel and
// the replica indices the PlacementPolicy gives it.
type RedisDCGroup struct {
	// DC is the data center, the OCM managed cluster name.
	DC string
	// Ordinals are the replica indices of the data center, sorted. The data center runs
	// len(Ordinals) pods (per shard in Cluster mode).
	Ordinals []int32
}

// RedisDataCenterGroups returns the Member data centers of a PlacementPolicy in rule
// order, with the replica indices below replicas. A rule with the Arbiter role, or
// without any index below replicas, holds no data and is skipped.
func RedisDataCenterGroups(pp *psapi.PlacementPolicy, replicas int32) []RedisDCGroup {
	if pp == nil || pp.Spec.ClusterSpreadConstraint == nil {
		return nil
	}
	var groups []RedisDCGroup
	for _, rule := range pp.Spec.ClusterSpreadConstraint.DistributionRules {
		if rule.Role == psapi.DCRoleArbiter {
			continue
		}
		var ordinals []int32
		for _, idx := range rule.ReplicaIndices {
			if idx >= 0 && idx < replicas {
				ordinals = append(ordinals, idx)
			}
		}
		if len(ordinals) == 0 {
			continue
		}
		sort.Slice(ordinals, func(i, j int) bool { return ordinals[i] < ordinals[j] })
		groups = append(groups, RedisDCGroup{DC: rule.ClusterName, Ordinals: ordinals})
	}
	return groups
}

// TotalReplicas is the replica count the PlacementPolicy splits across data centers:
// spec.cluster.replicas in Cluster mode (pods per shard, summed over the data centers),
// and spec.replicas otherwise. A distributed Standalone Redis runs one pod per data
// center, so its spec.replicas is the number of data centers.
func (r Redis) TotalReplicas() int32 {
	if r.Spec.Mode == RedisModeCluster && r.Spec.Cluster != nil && r.Spec.Cluster.Replicas != nil {
		return *r.Spec.Cluster.Replicas
	}
	if r.Spec.Replicas != nil {
		return *r.Spec.Replicas
	}
	return 1
}

// DataCenter returns the data center of a data center view, or "" for the Redis itself.
func (r Redis) DataCenter() string {
	return r.Annotations[RedisDataCenterAnnotation]
}

// ActiveDataCenter returns the pinned active data center of a distributed Redis.
func (r Redis) ActiveDataCenter() string {
	return r.Annotations[RedisActiveDCAnnotation]
}

// ForDataCenter returns the view of a distributed Redis for one data center. replicas
// is the number of pods the DC runs (per shard in Cluster mode) and placementPolicy the
// per DC PlacementPolicy that pins them to the DC.
func (r Redis) ForDataCenter(dc string, replicas int32, placementPolicy string) *Redis {
	out := r.DeepCopy()
	out.Annotations = meta_util.OverwriteKeys(out.Annotations, map[string]string{RedisDataCenterAnnotation: dc})
	if out.Spec.Mode == RedisModeCluster && out.Spec.Cluster != nil {
		out.Spec.Cluster.Replicas = &replicas
	} else {
		out.Spec.Replicas = &replicas
	}
	out.Spec.PodTemplate.Spec.PodPlacementPolicy = &core.LocalObjectReference{Name: placementPolicy}
	return out
}

// PetSetNameForDC is the PetSet of one data center, <db>-<dc>. In Cluster mode it is
// the base of the shard PetSet names, <db>-<dc>-shard<N>.
func (r Redis) PetSetNameForDC(dc string) string {
	return meta_util.NameWithSuffix(r.OffshootName(), dc)
}

// ShardPetSetNameForDC is the PetSet of one shard in one data center.
func (r Redis) ShardPetSetNameForDC(dc string, shard int) string {
	return fmt.Sprintf("%s-shard%d", r.PetSetNameForDC(dc), shard)
}

// GoverningServiceNameForDC is the headless governing Service of one data center,
// <db>-pods-<dc>. It selects only that DC's pods, so pod DNS inside a DC never
// resolves to a pod of another DC.
func (r Redis) GoverningServiceNameForDC(dc string) string {
	return meta_util.NameWithSuffix(meta_util.NameWithSuffix(r.ServiceName(), "pods"), dc)
}

// DCStateConfigMapName is the ConfigMap the operator ships to every data center. It
// tells the pods which DC is active and where the active master is, so a pod that
// starts in a standby DC replicates across data centers instead of electing itself.
func (r Redis) DCStateConfigMapName() string {
	return meta_util.NameWithSuffix(r.OffshootName(), "dc-state")
}

// PrimarySliceHost is the slice wide name of the active master: the primary Service
// exported to the KubeSlice slice, which selects only the writable master.
func (r Redis) PrimarySliceHost() string {
	return fmt.Sprintf("%s.%s.svc.%s", r.ServiceName(), r.Namespace, kubedb.KubeSliceDomainSuffix)
}

// OffshootDistributedDCStateName is the ManifestWork that carries the DC state ConfigMap.
func (r Redis) OffshootDistributedDCStateName() string {
	return meta_util.NameWithSuffix(r.OffshootName(), "dc-state")
}

// DataCenter returns the data center of a data center view, or "" for the sentinel itself.
func (rs RedisSentinel) DataCenter() string {
	return rs.Annotations[RedisDataCenterAnnotation]
}

// ForDataCenter returns the view of a distributed RedisSentinel for one data center.
func (rs RedisSentinel) ForDataCenter(dc string, replicas int32, placementPolicy string) *RedisSentinel {
	out := rs.DeepCopy()
	out.Annotations = meta_util.OverwriteKeys(out.Annotations, map[string]string{RedisDataCenterAnnotation: dc})
	out.Spec.Replicas = &replicas
	out.Spec.PodTemplate.Spec.PodPlacementPolicy = &core.LocalObjectReference{Name: placementPolicy}
	return out
}

// PetSetName is the sentinel PetSet, <sentinel> for a single cluster sentinel and
// <sentinel>-<dc> for the per data center view of a distributed one.
func (rs RedisSentinel) PetSetName() string {
	if dc := rs.DataCenter(); dc != "" {
		return rs.PetSetNameForDC(dc)
	}
	return rs.OffshootName()
}

// PetSetNameForDC is the sentinel PetSet of one data center.
func (rs RedisSentinel) PetSetNameForDC(dc string) string {
	return meta_util.NameWithSuffix(rs.OffshootName(), dc)
}

// GoverningServiceNameForDC is the headless governing Service of the sentinels of one
// data center.
func (rs RedisSentinel) GoverningServiceNameForDC(dc string) string {
	return meta_util.NameWithSuffix(meta_util.NameWithSuffix(rs.OffshootName(), "pods"), dc)
}
