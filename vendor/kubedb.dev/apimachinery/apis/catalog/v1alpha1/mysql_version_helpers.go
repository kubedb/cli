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

	"kubedb.dev/apimachinery/apis"
	"kubedb.dev/apimachinery/apis/catalog"
	"kubedb.dev/apimachinery/crds"

	"kmodules.xyz/client-go/apiextensions"
)

func (MySQLVersion) CustomResourceDefinition() *apiextensions.CustomResourceDefinition {
	return crds.MustCustomResourceDefinition(SchemeGroupVersion.WithResource(ResourcePluralMySQLVersion))
}

var _ apis.ResourceInfo = &MySQLVersion{}

func (m MySQLVersion) ResourceFQN() string {
	return fmt.Sprintf("%s.%s", ResourcePluralMySQLVersion, catalog.GroupName)
}

func (m MySQLVersion) ResourceShortCode() string {
	return ResourceCodeMySQLVersion
}

func (m MySQLVersion) ResourceKind() string {
	return ResourceKindMySQLVersion
}

func (m MySQLVersion) ResourceSingular() string {
	return ResourceSingularMySQLVersion
}

func (m MySQLVersion) ResourcePlural() string {
	return ResourcePluralMySQLVersion
}

func (m MySQLVersion) ValidateSpecs() error {
	if m.Spec.Version == "" ||
		m.Spec.DB.Image == "" ||
		m.Spec.Exporter.Image == "" ||
		m.Spec.InitContainer.Image == "" ||
		m.Spec.Coordinator.Image == "" {
		fields := []string{
			"spec.version",
			"spec.db.image",
			"spec.exporter.image",
			"spec.initContainer.image",
			"spec.coordinator.image",
		}
		return fmt.Errorf("atleast one of the following specs is not set for mysqlVersion %q: %s", m.Name, strings.Join(fields, ", "))
	}
	return nil
}

// UpdateConstraintsFor returns the allowlist and denylist of versions that a MySQL of the given
// topology can be updated to. topology is nil for a standalone server, otherwise it is the
// mode of spec.topology (GroupReplication, InnoDBCluster, SemiSync, RemoteReplica).
// InnoDBCluster uses its own lists when set, and falls back to the groupReplication lists otherwise.
func (m MySQLVersion) UpdateConstraintsFor(mode *string) (allowlist, denylist []string) {
	c := m.Spec.UpdateConstraints
	if mode == nil {
		return c.Allowlist.Standalone, c.Denylist.Standalone
	}
	if *mode == "InnoDBCluster" && (len(c.Allowlist.InnoDBCluster) > 0 || len(c.Denylist.InnoDBCluster) > 0) {
		return c.Allowlist.InnoDBCluster, c.Denylist.InnoDBCluster
	}
	return c.Allowlist.GroupReplication, c.Denylist.GroupReplication
}
