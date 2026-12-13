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

	"kubedb.dev/apimachinery/apis"
	catalog "kubedb.dev/apimachinery/apis/catalog/v1alpha1"
	"kubedb.dev/apimachinery/apis/kubedb"
	"kubedb.dev/apimachinery/crds"

	"github.com/Masterminds/semver/v3"
	"github.com/pkg/errors"
	promapi "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	"gomodules.xyz/pointer"
	core "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	kmapi "kmodules.xyz/client-go/api/v1"
	"kmodules.xyz/client-go/apiextensions"
	core_util "kmodules.xyz/client-go/core/v1"
	meta_util "kmodules.xyz/client-go/meta"
	"kmodules.xyz/client-go/policy/secomp"
	appcat "kmodules.xyz/custom-resources/apis/appcatalog/v1alpha1"
	mona "kmodules.xyz/monitoring-agent-api/api/v1"
	ofstv2 "kmodules.xyz/offshoot-api/api/v2"
	pslister "kubeops.dev/petset/client/listers/apps/v1"
)

const (
	RedisShardAffinityTemplateVar = "SHARD_INDEX"
)

func (*Redis) Hub() {}

func (r Redis) CustomResourceDefinition() *apiextensions.CustomResourceDefinition {
	return crds.MustCustomResourceDefinition(SchemeGroupVersion.WithResource(ResourcePluralRedis))
}

func (r *Redis) AsOwner() *metav1.OwnerReference {
	return metav1.NewControllerRef(r, SchemeGroupVersion.WithKind(ResourceKindRedis))
}

var _ apis.ResourceInfo = &Redis{}

func (r Redis) OffshootName() string {
	return r.Name
}

func (r Redis) OffshootSelectors(extraSelectors ...map[string]string) map[string]string {
	selector := map[string]string{
		meta_util.NameLabelKey:      r.ResourceFQN(),
		meta_util.InstanceLabelKey:  r.Name,
		meta_util.ManagedByLabelKey: kubedb.GroupName,
	}
	if r.Spec.Distributed {
		// The ManifestWork watcher only routes a ManifestWork back to its database when
		// it carries the namespace label, because ManifestWorks live in the per-cluster
		// namespace on the hub, not in the database namespace.
		selector[meta_util.NamespaceLabelKey] = r.Namespace
	}
	if dc := r.DataCenter(); dc != "" {
		// A per data center view selects only the pods of its own data center, so the
		// PetSets of different data centers never adopt each other's pods.
		selector[RedisDataCenterLabel] = dc
	}
	return meta_util.OverwriteKeys(selector, extraSelectors...)
}

func (r Redis) OffshootLabels() map[string]string {
	return r.offshootLabels(r.OffshootSelectors(), nil)
}

func (r Redis) PodLabels(extraLabels ...map[string]string) map[string]string {
	return r.offshootLabels(meta_util.OverwriteKeys(r.OffshootSelectors(), extraLabels...), r.Spec.PodTemplate.Labels)
}

func (r Redis) PodControllerLabels(extraLabels ...map[string]string) map[string]string {
	return r.offshootLabels(meta_util.OverwriteKeys(r.OffshootSelectors(), extraLabels...), r.Spec.PodTemplate.Controller.Labels)
}

func (r Redis) SidekickLabels(skName string) map[string]string {
	return meta_util.OverwriteKeys(nil, kubedb.CommonSidekickLabels(), map[string]string{
		meta_util.InstanceLabelKey: skName,
		kubedb.SidekickOwnerName:   r.Name,
		kubedb.SidekickOwnerKind:   r.ResourceFQN(),
	})
}

func (r Redis) ServiceLabels(alias ServiceAlias, extraLabels ...map[string]string) map[string]string {
	svcTemplate := GetServiceTemplate(r.Spec.ServiceTemplates, alias)
	return r.offshootLabels(meta_util.OverwriteKeys(r.OffshootSelectors(), extraLabels...), svcTemplate.Labels)
}

func (r Redis) offshootLabels(selector, overrides map[string]string) map[string]string {
	selector[meta_util.ComponentLabelKey] = kubedb.ComponentDatabase
	return meta_util.FilterKeys(kubedb.GroupName, selector, meta_util.OverwriteKeys(nil, r.Labels, overrides))
}

func (r Redis) ResourceFQN() string {
	return fmt.Sprintf("%s.%s", ResourcePluralRedis, kubedb.GroupName)
}

func (r Redis) ResourceShortCode() string {
	return ResourceCodeRedis
}

func (r Redis) ResourceKind() string {
	return ResourceKindRedis
}

func (r Redis) ResourceSingular() string {
	return ResourceSingularRedis
}

func (r Redis) ResourcePlural() string {
	return ResourcePluralRedis
}

func (r Redis) GetAuthSecretName() string {
	if r.Spec.AuthSecret != nil && r.Spec.AuthSecret.Name != "" {
		return r.Spec.AuthSecret.Name
	}
	return meta_util.NameWithSuffix(r.OffshootName(), "auth")
}

// ACLSecretName returns the name of the ACL secret maintained by the operator.
// It is seeded from spec.configuration.acl.secretRef (if provided) and updated
// on each reconfigure ops request.
func (r Redis) ACLSecretName() string {
	uid := string(r.UID)
	return meta_util.NameWithSuffix(meta_util.NameWithSuffix(r.OffshootName(), "acl"), uid[len(uid)-6:])
}

func (r Redis) ServiceName() string {
	return r.OffshootName()
}

func (r Redis) StandbyServiceName() string {
	return meta_util.NameWithPrefix(r.ServiceName(), "standby")
}

func (r Redis) GoverningServiceName() string {
	if dc := r.DataCenter(); dc != "" {
		return r.GoverningServiceNameForDC(dc)
	}
	return meta_util.NameWithSuffix(r.ServiceName(), "pods")
}

func (r Redis) ConfigSecretName() string {
	uid := string(r.UID)
	return meta_util.NameWithSuffix(r.OffshootName(), uid[len(uid)-6:])
}

func (r Redis) BaseNameForShard() string {
	return fmt.Sprintf("%s-shard", r.PetSetName())
}

// PetSetName is the PetSet of a Standalone or Sentinel mode Redis, <db> for a single
// cluster Redis and <db>-<dc> for the per data center view of a distributed Redis.
// In Cluster mode it is the base of the shard PetSet names.
func (r Redis) PetSetName() string {
	if dc := r.DataCenter(); dc != "" {
		return r.PetSetNameForDC(dc)
	}
	return r.OffshootName()
}

func (r Redis) PetSetNameWithShard(i int) string {
	return fmt.Sprintf("%s%d", r.BaseNameForShard(), i)
}

func (r Redis) Address() string {
	if r.Spec.Distributed {
		return fmt.Sprintf("%v.%v.svc.%s:%d", r.Name, r.Namespace, kubedb.KubeSliceDomainSuffix, kubedb.RedisDatabasePort)
	}
	return fmt.Sprintf("%v.%v.svc:%d", r.Name, r.Namespace, kubedb.RedisDatabasePort)
}

// IsDistributed reports whether the Redis pods run on OCM managed (spoke) clusters.
func (r Redis) IsDistributed() bool {
	return r.Spec.Distributed
}

// OffshootDistributedRBACName is the ManifestWork that carries the ServiceAccount,
// Role and RoleBinding of a distributed Redis to each spoke cluster.
func (r Redis) OffshootDistributedRBACName() string {
	return meta_util.NameWithSuffix(r.OffshootName(), kubedb.DistributedRBACNameSuffix)
}

// OffshootDistributedServiceExportName is the ManifestWork that carries the KubeSlice
// ServiceExports of a distributed Redis to each spoke cluster.
func (r Redis) OffshootDistributedServiceExportName() string {
	return meta_util.NameWithSuffix(r.OffshootName(), kubedb.DistributedServiceExportNameSuffix)
}

// OffshootDistributedServiceName is the ManifestWork that carries the in-cluster
// Services (governing, primary, standby) of a distributed Redis to each spoke cluster.
func (r Redis) OffshootDistributedServiceName() string {
	return meta_util.NameWithSuffix(r.OffshootName(), "services")
}

// OffshootDistributedAuthSecretName is the ManifestWork that carries the auth Secret.
func (r Redis) OffshootDistributedAuthSecretName() string {
	return meta_util.NameWithSuffix(r.OffshootName(), kubedb.DistributedAuthSecretNameSuffix)
}

// OffshootDistributedTLSName is the ManifestWork that carries the TLS certificate Secrets.
func (r Redis) OffshootDistributedTLSName() string {
	return meta_util.NameWithSuffix(r.OffshootName(), kubedb.DistributedTLSSecretNameSuffix)
}

// OffshootDistributedConfigSecretName is the ManifestWork that carries the config Secrets.
func (r Redis) OffshootDistributedConfigSecretName() string {
	return meta_util.NameWithSuffix(r.OffshootName(), kubedb.DistributedCustomConfigSecretNameSuffix)
}

type redisApp struct {
	*Redis
}

func (r redisApp) Name() string {
	return r.Redis.Name
}

func (r redisApp) Type() appcat.AppType {
	return appcat.AppType(fmt.Sprintf("%s/%s", kubedb.GroupName, ResourceSingularRedis))
}

func (r Redis) AppBindingMeta() appcat.AppBindingMeta {
	return &redisApp{&r}
}

type redisStatsService struct {
	*Redis
}

func (r redisStatsService) GetNamespace() string {
	return r.Redis.GetNamespace()
}

func (r redisStatsService) ServiceName() string {
	return r.OffshootName() + "-stats"
}

func (r redisStatsService) ServiceMonitorName() string {
	return r.ServiceName()
}

func (p redisStatsService) ServiceMonitorAdditionalLabels() map[string]string {
	return p.OffshootLabels()
}

func (r redisStatsService) Path() string {
	return kubedb.DefaultStatsPath
}

func (r redisStatsService) Scheme() string {
	sc := promapi.SchemeHTTP
	return sc.String()
}

func (r redisStatsService) TLSConfig() *promapi.TLSConfig {
	return nil
}

func (r Redis) StatsService() mona.StatsAccessor {
	return &redisStatsService{&r}
}

func (r Redis) StatsServiceLabels() map[string]string {
	return r.ServiceLabels(StatsServiceAlias, map[string]string{kubedb.LabelRole: kubedb.RoleStats})
}

func (r *Redis) SetDefaults(rdVersion *catalog.RedisVersion) error {
	if r == nil {
		return nil
	}

	curVersion, err := semver.NewVersion(rdVersion.Spec.Version)
	if err != nil {
		return fmt.Errorf("can't get the semvar version from RedisVersion spec. err: %v", err)
	}
	if rdVersion.Spec.Distribution == catalog.RedisDistroOfficial && curVersion.Major() <= 4 {
		r.Spec.DisableAuth = true
	}

	if r.Spec.Halted {
		if r.Spec.DeletionPolicy == DeletionPolicyDoNotTerminate {
			return errors.New(`Can't halt, since termination policy is 'DoNotTerminate'`)
		}
		r.Spec.DeletionPolicy = DeletionPolicyHalt
	}
	if r.Spec.DeletionPolicy == "" {
		r.Spec.DeletionPolicy = DeletionPolicyDelete
	}

	if r.Spec.Replicas == nil && r.Spec.Mode != RedisModeCluster {
		r.Spec.Replicas = pointer.Int32P(1)
	}

	r.copyRedisConfigurationField()

	// perform defaulting
	switch r.Spec.Mode {
	case "":
		r.Spec.Mode = RedisModeStandalone
	case RedisModeCluster:
		if r.Spec.Cluster == nil {
			r.Spec.Cluster = &RedisClusterSpec{}
		}
		if r.Spec.Cluster.Shards == nil {
			r.Spec.Cluster.Shards = pointer.Int32P(3)
		}
		if r.Spec.Cluster.Replicas == nil {
			r.Spec.Cluster.Replicas = pointer.Int32P(2)
		}
	case RedisModeSentinel:
		if r.Spec.SentinelRef != nil && r.Spec.SentinelRef.Namespace == "" {
			r.Spec.SentinelRef.Namespace = r.Namespace
		}
	}

	if r.Spec.StorageType == "" {
		r.Spec.StorageType = StorageTypeDurable
	}

	if !r.Spec.DisableAuth {
		if r.Spec.AuthSecret == nil {
			r.Spec.AuthSecret = &SecretReference{}
		}
		if r.Spec.AuthSecret.Kind == "" {
			r.Spec.AuthSecret.Kind = kubedb.ResourceKindSecret
		}
	}

	r.setDefaultContainerSecurityContext(rdVersion, &r.Spec.PodTemplate)
	r.setDefaultContainerResourceLimits(&r.Spec.PodTemplate)

	if r.Spec.PodTemplate.Spec.ServiceAccountName == "" {
		r.Spec.PodTemplate.Spec.ServiceAccountName = r.OffshootName()
	}

	labels := r.OffshootSelectors()
	if r.Spec.Mode == RedisModeCluster {
		labels[kubedb.RedisShardKey] = r.ShardNodeTemplate()
	}

	r.SetTLSDefaults()
	r.SetHealthCheckerDefaults()

	r.Spec.Monitor.SetDefaults()
	if r.Spec.Monitor != nil && r.Spec.Monitor.Prometheus != nil {
		if r.Spec.Monitor.Prometheus.Exporter.SecurityContext.RunAsUser == nil {
			r.Spec.Monitor.Prometheus.Exporter.SecurityContext.RunAsUser = rdVersion.Spec.SecurityContext.RunAsUser
		}
		if r.Spec.Monitor.Prometheus.Exporter.SecurityContext.RunAsGroup == nil {
			r.Spec.Monitor.Prometheus.Exporter.SecurityContext.RunAsGroup = rdVersion.Spec.SecurityContext.RunAsUser
		}
	}

	return nil
}

func (r *Redis) copyRedisConfigurationField() {
	// Skip if there are no deprecated fields to copy
	if r.Spec.ConfigSecret == nil && r.Spec.Acl == nil {
		return
	}

	// Initialize Configuration if nil
	if r.Spec.Configuration == nil {
		r.Spec.Configuration = &RedisConfiguration{}
	}

	// Copy deprecated ConfigSecret to Configuration.SecretName
	cnf := r.Spec.Configuration.ConfigurationSpec
	if cnf.SecretName == "" && cnf.Inline == nil && r.Spec.ConfigSecret != nil && r.Spec.ConfigSecret.Name != "" {
		r.Spec.Configuration.SecretName = r.Spec.ConfigSecret.Name
	}
	r.Spec.ConfigSecret = nil

	// Copy deprecated Acl to Configuration.Acl
	if r.Spec.Configuration.Acl == nil && r.Spec.Acl != nil {
		r.Spec.Configuration.Acl = r.Spec.Acl
		r.Spec.Acl = nil
	}
}

func (r *Redis) SetHealthCheckerDefaults() {
	if r.Spec.HealthChecker.PeriodSeconds == nil {
		r.Spec.HealthChecker.PeriodSeconds = pointer.Int32P(10)
	}
	if r.Spec.HealthChecker.TimeoutSeconds == nil {
		r.Spec.HealthChecker.TimeoutSeconds = pointer.Int32P(10)
	}
	if r.Spec.HealthChecker.FailureThreshold == nil {
		r.Spec.HealthChecker.FailureThreshold = pointer.Int32P(1)
	}
}

func (r *Redis) SetTLSDefaults() {
	if r.Spec.TLS == nil || r.Spec.TLS.IssuerRef == nil {
		return
	}
	r.Spec.TLS.Certificates = kmapi.SetMissingSecretNameForCertificate(r.Spec.TLS.Certificates, string(RedisServerCert), r.CertificateName(RedisServerCert))
	r.Spec.TLS.Certificates = kmapi.SetMissingSecretNameForCertificate(r.Spec.TLS.Certificates, string(RedisClientCert), r.CertificateName(RedisClientCert))
	r.Spec.TLS.Certificates = kmapi.SetMissingSecretNameForCertificate(r.Spec.TLS.Certificates, string(RedisMetricsExporterCert), r.CertificateName(RedisMetricsExporterCert))
}

func (r *RedisSpec) GetPersistentSecrets() []string {
	if r == nil {
		return nil
	}

	var secrets []string
	if !IsVirtualAuthSecretReferred(r.AuthSecret) && r.AuthSecret != nil && r.AuthSecret.Name != "" {
		secrets = append(secrets, r.AuthSecret.Name)
	}
	return secrets
}

func (r *Redis) setDefaultContainerSecurityContext(rdVersion *catalog.RedisVersion, podTemplate *ofstv2.PodTemplateSpec) {
	if podTemplate == nil {
		podTemplate = &ofstv2.PodTemplateSpec{}
	}

	if podTemplate.Spec.SecurityContext == nil {
		podTemplate.Spec.SecurityContext = &core.PodSecurityContext{}
	}
	if podTemplate.Spec.SecurityContext.FSGroup == nil {
		podTemplate.Spec.SecurityContext.FSGroup = rdVersion.Spec.SecurityContext.RunAsUser
	}

	dbContainer := core_util.GetContainerByName(podTemplate.Spec.Containers, kubedb.RedisContainerName)
	if dbContainer == nil {
		dbContainer = &core.Container{
			Name: kubedb.RedisContainerName,
		}
	}
	if dbContainer.SecurityContext == nil {
		dbContainer.SecurityContext = &core.SecurityContext{}
	}
	r.assignDefaultContainerSecurityContext(rdVersion, dbContainer.SecurityContext)
	podTemplate.Spec.Containers = core_util.UpsertContainer(podTemplate.Spec.Containers, *dbContainer)

	initContainer := core_util.GetContainerByName(podTemplate.Spec.InitContainers, kubedb.RedisInitContainerName)
	if initContainer == nil {
		initContainer = &core.Container{
			Name: kubedb.RedisInitContainerName,
		}
	}
	if initContainer.SecurityContext == nil {
		initContainer.SecurityContext = &core.SecurityContext{}
	}
	r.assignDefaultContainerSecurityContext(rdVersion, initContainer.SecurityContext)
	podTemplate.Spec.InitContainers = core_util.UpsertContainer(podTemplate.Spec.InitContainers, *initContainer)

	if r.Spec.Mode == RedisModeSentinel {
		coordinatorContainer := core_util.GetContainerByName(podTemplate.Spec.Containers, kubedb.RedisCoordinatorContainerName)
		if coordinatorContainer == nil {
			coordinatorContainer = &core.Container{
				Name: kubedb.RedisCoordinatorContainerName,
			}
		}
		if coordinatorContainer.SecurityContext == nil {
			coordinatorContainer.SecurityContext = &core.SecurityContext{}
		}
		r.assignDefaultContainerSecurityContext(rdVersion, coordinatorContainer.SecurityContext)
		podTemplate.Spec.Containers = core_util.UpsertContainer(podTemplate.Spec.Containers, *coordinatorContainer)
	}
}

func (r *Redis) assignDefaultContainerSecurityContext(rdVersion *catalog.RedisVersion, sc *core.SecurityContext) {
	if sc.AllowPrivilegeEscalation == nil {
		sc.AllowPrivilegeEscalation = pointer.BoolP(false)
	}
	if sc.Capabilities == nil {
		sc.Capabilities = &core.Capabilities{
			Drop: []core.Capability{"ALL"},
		}
	}
	if sc.RunAsNonRoot == nil {
		sc.RunAsNonRoot = pointer.BoolP(true)
	}
	if sc.RunAsUser == nil {
		sc.RunAsUser = rdVersion.Spec.SecurityContext.RunAsUser
	}
	if sc.RunAsGroup == nil {
		sc.RunAsGroup = rdVersion.Spec.SecurityContext.RunAsUser
	}
	if sc.SeccompProfile == nil {
		sc.SeccompProfile = secomp.DefaultSeccompProfile()
	}
}

func (r *Redis) setDefaultContainerResourceLimits(podTemplate *ofstv2.PodTemplateSpec) {
	dbContainer := core_util.GetContainerByName(podTemplate.Spec.Containers, kubedb.RedisContainerName)
	if dbContainer != nil {
		apis.SetDefaultResourceLimits(&dbContainer.Resources, kubedb.DefaultResources)
	}

	initContainer := core_util.GetContainerByName(podTemplate.Spec.InitContainers, kubedb.RedisInitContainerName)
	if initContainer != nil && (initContainer.Resources.Requests == nil && initContainer.Resources.Limits == nil) {
		apis.SetDefaultResourceLimits(&initContainer.Resources, kubedb.DefaultInitContainerResource)
	}

	if r.Spec.Mode == RedisModeSentinel {
		coordinatorContainer := core_util.GetContainerByName(podTemplate.Spec.Containers, kubedb.RedisCoordinatorContainerName)
		if coordinatorContainer != nil && (coordinatorContainer.Resources.Requests == nil && coordinatorContainer.Resources.Limits == nil) {
			apis.SetDefaultResourceLimits(&coordinatorContainer.Resources, kubedb.CoordinatorDefaultResources)
		}
	}

	apis.SetDefaultResizePolicy(podTemplate.Spec.Containers, podTemplate.Spec.InitContainers)
}

func (r Redis) ShardNodeTemplate() string {
	if r.Spec.Mode == RedisModeStandalone {
		panic("shard template is not applicable to a standalone redis server")
	}
	return fmt.Sprintf("${%s}", RedisShardAffinityTemplateVar)
}

// CertificateName returns the default certificate name and/or certificate secret name for a certificate alias
func (r *Redis) CertificateName(alias RedisCertificateAlias) string {
	return meta_util.NameWithSuffix(r.Name, fmt.Sprintf("%s-cert", string(alias)))
}

// GetCertSecretName returns the secret name for a certificate alias if any provide,
// otherwise returns default certificate secret name for the given alias.
func (r *Redis) GetCertSecretName(alias RedisCertificateAlias) string {
	if r.Spec.TLS != nil {
		name, ok := kmapi.GetCertificateSecretName(r.Spec.TLS.Certificates, string(alias))
		if ok {
			return name
		}
	}
	return r.CertificateName(alias)
}

func (r *Redis) ReplicasAreReady(lister pslister.PetSetLister) (bool, string, error) {
	// Desire number of PetSets
	expectedItems := 1
	if r.Spec.Mode == RedisModeCluster {
		expectedItems = int(pointer.Int32(r.Spec.Cluster.Shards))
	}
	if r.Spec.Distributed {
		// One PetSet (per shard) in every data center. The data centers are known only
		// once the operator has written the DR status; until then the PetSets of the
		// data centers created so far must not count as all of them.
		if r.Status.DisasterRecovery == nil || len(r.Status.DisasterRecovery.DataCenters) == 0 {
			return false, "Waiting for the data center status of the distributed Redis.", nil
		}
		expectedItems *= len(r.Status.DisasterRecovery.DataCenters)
	}
	return checkReplicas(lister.PetSets(r.Namespace), labels.SelectorFromSet(r.OffshootLabels()), expectedItems)
}

func (r *Redis) GetDeletionPolicy() string {
	return string(r.Spec.DeletionPolicy)
}

func (r *Redis) GetPersistentSecrets() []string {
	return r.Spec.GetPersistentSecrets()
}
