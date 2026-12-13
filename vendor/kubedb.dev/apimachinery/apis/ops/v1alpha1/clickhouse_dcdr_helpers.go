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

package v1alpha1

import (
	"fmt"
	"strings"

	olddbapi "kubedb.dev/apimachinery/apis/kubedb/v1alpha2"
)

// ClickHouseDCDRSupportedOpsTypes are the ops request types with a DC-DR implementation, in the
// order they are listed to users.
var ClickHouseDCDRSupportedOpsTypes = []ClickHouseOpsRequestType{
	ClickHouseOpsRequestTypeRestart,
	ClickHouseOpsRequestTypeVerticalScaling,
	ClickHouseOpsRequestTypeReconfigure,
	ClickHouseOpsRequestTypeRotateAuth,
	ClickHouseOpsRequestTypeReconfigureTLS,
	ClickHouseOpsRequestTypeUpdateVersion,
	ClickHouseOpsRequestTypeVolumeExpansion,
}

// clickHouseDCDRNeverSupported are the types a DC-DR ClickHouse refuses by design, with the reason.
var clickHouseDCDRNeverSupported = map[ClickHouseOpsRequestType]string{
	ClickHouseOpsRequestTypeStorageMigration: "it moves the data through Jobs and PersistentVolumes of the hub cluster, " +
		"while the data of a DC-DR ClickHouse lives in the spoke clusters",
}

// ClickHouseDCDROpsRefusal returns why a DC-DR ClickHouse cannot run this ops request, or "" when
// it can (or when the database is not DC-DR).
func ClickHouseDCDROpsRefusal(db *olddbapi.ClickHouse, req *ClickHouseOpsRequest) string {
	if db == nil || req == nil || !db.IsDCDRDistributed() {
		return ""
	}
	t := req.Spec.Type
	if why, ok := clickHouseDCDRNeverSupported[t]; ok {
		return fmt.Sprintf("%s is not supported for a DC-DR ClickHouse: %s", t, why)
	}
	switch t {
	case ClickHouseOpsRequestTypeHorizontalScaling:
		return "HorizontalScaling is not supported for a DC-DR ClickHouse yet: the replicas of each data center " +
			"follow its PlacementPolicy, the Keeper ensemble is fixed at three per data center, and adding a shard " +
			"needs a resharding plan"
	case ClickHouseOpsRequestTypeVerticalScaling:
		if vs := req.Spec.VerticalScaling; vs != nil && vs.Mode == VerticalScalingModeInPlace {
			return "VerticalScaling with mode InPlace is not supported for a DC-DR ClickHouse: the pods run in the spoke " +
				"clusters and can only be replaced, not resized, from the hub; use mode Restart"
		}
	case ClickHouseOpsRequestTypeVolumeExpansion:
		if ve := req.Spec.VolumeExpansion; ve != nil && ve.Mode == VolumeExpansionModeOffline {
			return "VolumeExpansion with mode Offline is not supported for a DC-DR ClickHouse: it recreates pods and " +
				"volumes in the hub cluster; use mode Online"
		}
	case ClickHouseOpsRequestTypeReconfigureTLS:
		if tls := req.Spec.TLS; tls != nil && tls.Remove {
			return "ReconfigureTLS with remove is not supported for a DC-DR ClickHouse: the interserver protocol of " +
				"every replica in both data centers would change at once"
		}
		if db.Spec.TLS == nil {
			return "ReconfigureTLS on a DC-DR ClickHouse without TLS is not supported: enabling TLS changes the " +
				"interserver protocol of every replica in both data centers at once; create the database with spec.tls"
		}
	}
	for _, s := range ClickHouseDCDRSupportedOpsTypes {
		if s == t {
			return ""
		}
	}
	names := make([]string, 0, len(ClickHouseDCDRSupportedOpsTypes))
	for _, s := range ClickHouseDCDRSupportedOpsTypes {
		names = append(names, string(s))
	}
	return fmt.Sprintf("%s is not supported for a DC-DR ClickHouse yet (supported: %s): its pods run in the spoke clusters",
		t, strings.Join(names, ", "))
}
