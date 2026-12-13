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

import "strings"

// DCDRExternalMembersAnnotation, when "true", tells the operator not to run the per data center
// clusters itself: each Member data center already runs its own Elasticsearch cluster, and the hub
// only orchestrates CCR, promotion and switchover across them.
const DCDRExternalMembersAnnotation = "dr.kubedb.com/external-members"

// IsDCDRDistributed reports whether this Elasticsearch is a cross data center disaster recovery
// deployment: a distributed database explicitly opted in with the DC-DR annotation
// (DCDREnabledAnnotation).
func (e Elasticsearch) IsDCDRDistributed() bool {
	return e.Spec.Distributed && e.Annotations[DCDREnabledAnnotation] == "true"
}

// HasExternalMembers reports whether the per data center clusters of a DC-DR Elasticsearch are
// managed outside this operator (see DCDRExternalMembersAnnotation).
func (e Elasticsearch) HasExternalMembers() bool {
	return e.Annotations[DCDRExternalMembersAnnotation] == "true"
}

// PlacementPolicyName returns the PlacementPolicy that makes the database DC-DR and names its data
// centers and failover group.
func (e Elasticsearch) PlacementPolicyName() string {
	ref := e.Spec.PodTemplate.Spec.PodPlacementPolicy
	if t := e.Spec.Topology; t != nil {
		ref = t.Master.PodTemplate.Spec.PodPlacementPolicy
	}
	if ref == nil {
		return ""
	}
	return ref.Name
}

// PerDCPlacementPolicyName names the single data center PlacementPolicy the operator writes on the
// hub for one of the database's PlacementPolicies: <policy>-<dc>, one per PetSet and data center.
func PerDCPlacementPolicyName(policy, dc string) string { return policy + "-" + dc }

// DCScopedName returns the per data center form of a name derived from the database's offshoot
// name: <db>[suffix] becomes <db>-<dc>[suffix].
func (e Elasticsearch) DCScopedName(dc, name string) string {
	o := e.OffshootName()
	return o + "-" + dc + strings.TrimPrefix(name, o)
}

// DeliveryManifestWorkName names the ManifestWork that carries a DC-DR database's Secrets, RBAC,
// Services and exports to each data center (in that data center's hub namespace).
func (e Elasticsearch) DeliveryManifestWorkName() string {
	return e.Namespace + "-" + e.OffshootName() + "-dcdr"
}

// MarkerReaderName names the marker-reader Role and RoleBinding in the shared marker namespace.
func (e Elasticsearch) MarkerReaderName() string {
	return e.Namespace + "-" + e.OffshootName() + "-marker-reader"
}
