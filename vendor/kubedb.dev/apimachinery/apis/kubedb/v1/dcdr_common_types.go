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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// DRPhase is the cross data center disaster recovery (DC-DR) phase of a distributed database. Each
// database reports the phases its design has.
type DRPhase string

const (
	// DRPhaseSteady: the active data center serves writes and the standby follows it.
	DRPhaseSteady DRPhase = "Steady"
	// DRPhaseSwitchingOver: a planned switchover is moving the active data center.
	DRPhaseSwitchingOver DRPhase = "SwitchingOver"
	// DRPhaseFailingOver: the standby data center is taking over after the primary-DC Lease moved.
	DRPhaseFailingOver DRPhase = "FailingOver"
	// DRPhaseFailingBack: the old active data center is rejoining as the standby.
	DRPhaseFailingBack DRPhase = "FailingBack"
	// DRPhaseDegraded: only one data center is usable.
	DRPhaseDegraded DRPhase = "Degraded"
	// DRPhaseRebuilding: a returning data center is being rebuilt from the active one.
	DRPhaseRebuilding DRPhase = "Rebuilding"
)

// DisasterRecoveryCommonStatus is the part of the DC-DR status every distributed database reports.
// Database status types embed it inline, so its fields keep their JSON names.
type DisasterRecoveryCommonStatus struct {
	// ActiveDC is the data center that holds the primary-DC Lease and serves writes.
	// +optional
	ActiveDC string `json:"activeDC,omitempty"`

	// Phase is the DC-DR phase.
	// +optional
	Phase DRPhase `json:"phase,omitempty"`

	// LastTransitionTime is when ActiveDC last changed.
	// +optional
	LastTransitionTime *metav1.Time `json:"lastTransitionTime,omitempty"`

	// Protected reports whether a data center other than the active one can take over within the
	// lag budget, as of a fresh observation. nil means unknown, which must be treated as unprotected.
	// +optional
	Protected *bool `json:"protected,omitempty"`

	// ProtectionMessage explains the current value of Protected.
	// +optional
	ProtectionMessage string `json:"protectionMessage,omitempty"`
}
