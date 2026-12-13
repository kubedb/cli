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
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	core "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	MilvusGVR        = schema.GroupVersionResource{Group: "kubedb.com", Version: "v1alpha2", Resource: "milvuses"}
	MilvusVersionGVR = schema.GroupVersionResource{Group: "catalog.kubedb.com", Version: "v1alpha1", Resource: "milvusversions"}
	PetSetGVR        = schema.GroupVersionResource{Group: "apps.k8s.appscode.com", Version: "v1", Resource: "petsets"}
)

const (
	// LabelRelease marks the objects this command creates for one adoption.
	LabelRelease = "adopt.kubedb.com/release"
	stateKey     = "state.json"

	annOrphanOnDelete = "kubedb.com/milvus-orphan-on-delete"
	labelRole         = "kubedb.com/role"
	labelNodeGroup    = "kubedb.com/node-group"
	labelInstance     = "app.kubernetes.io/instance"
	labelManagedBy    = "app.kubernetes.io/managed-by"

	milvusContainerName = "milvus"
)

func stateConfigMapName(name string) string      { return name + "-adopt" }
func authSecretName(name string) string          { return name + "-auth" }
func objectStorageSecretName(name string) string { return name + "-object-storage" }
func serverTLSSecretName(name string) string     { return name + "-tls-server" }
func etcdTLSSecretName(name string) string       { return name + "-etcd-tls" }
func caIssuerName(name string) string            { return name + "-ca" }
func configSecretName(name string) string        { return name + "-adopt-config" }

// petSetName is the KubeDB PetSet that replaces a Unit.
func petSetName(name string, u Unit) string {
	n := name + "-" + u.Role
	if u.Group != "" {
		n += "-" + u.Group
	}
	return n
}

// kubedbSelector selects the KubeDB pods of a Unit.
func kubedbSelector(name string, u Unit) map[string]string {
	sel := map[string]string{labelInstance: name, labelRole: u.Role}
	if u.Group != "" {
		sel[labelNodeGroup] = u.Group
	}
	return sel
}

// adoptObjects are the objects an adoption creates, in creation order.
type adoptObjects struct {
	Secrets []*core.Secret
	Issuer  *unstructured.Unstructured
	State   *core.ConfigMap
	Milvus  *unstructured.Unstructured
}

// renderInput is everything the objects are built from.
type renderInput struct {
	Namespace      string
	Name           string
	Version        string
	Release        string
	Source         *Source
	AuthSecret     string // existing Secret to use; "" with RootUser set creates one
	RootUser       string
	RootPassword   string
	DisableAuth    bool
	EtcdAuthSecret string
	// EtcdEndpoints replace the config's when set (qualified with the namespace).
	EtcdEndpoints []string
	EtcdTLS       *tlsMaterial
	TLS           *adoptionTLS
	RestrictedSCC bool
	ObjStore      *objectStorageTLS // nil: the object storage is reached as it is today
}

func newState(in renderInput) *State {
	st := &State{Release: in.Release, Name: in.Name, Phase: phasePlanned, Units: in.Source.Units}
	if svc := in.Source.Service; svc != nil && svc.Name == in.Name {
		rec := recordService(*svc)
		st.Service = &rec
	}
	return st
}

func render(in renderInput, st *State) (*adoptObjects, error) {
	cfg := in.Source.Config
	objs := &adoptObjects{}
	lbl := map[string]string{LabelRelease: in.Release}

	authName := in.AuthSecret
	if !in.DisableAuth && authName == "" {
		authName = authSecretName(in.Name)
		objs.Secrets = append(objs.Secrets, &core.Secret{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
			ObjectMeta: metav1.ObjectMeta{Name: authName, Namespace: in.Namespace, Labels: lbl},
			Type:       core.SecretTypeBasicAuth,
			StringData: map[string]string{core.BasicAuthUsernameKey: in.RootUser, core.BasicAuthPasswordKey: in.RootPassword},
		})
	}
	objs.Secrets = append(objs.Secrets, &core.Secret{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{Name: objectStorageSecretName(in.Name), Namespace: in.Namespace, Labels: lbl},
		Type:       core.SecretTypeOpaque,
		StringData: in.ObjStore.storageData(objectStorageData(cfg)),
	})
	carried, err := carriedConfig(in.ObjStore.carry(cfg))
	if err != nil {
		return nil, err
	}
	objs.Secrets = append(objs.Secrets, &core.Secret{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{Name: configSecretName(in.Name), Namespace: in.Namespace, Labels: lbl},
		Type:       core.SecretTypeOpaque,
		StringData: map[string]string{"milvus.yaml": carried},
	})

	raw, err := json.Marshal(st)
	if err != nil {
		return nil, err
	}
	objs.State = &core.ConfigMap{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
		ObjectMeta: metav1.ObjectMeta{Name: stateConfigMapName(in.Name), Namespace: in.Namespace, Labels: lbl},
		Data:       map[string]string{stateKey: string(raw)},
	}

	// secretFor returns the Secret that holds m: the running one when KubeDB can
	// read it as it is, otherwise a copy that rollback removes again.
	secretFor := func(m *tlsMaterial, copyName string) string {
		if m.Secret != "" {
			return m.Secret
		}
		objs.Secrets = append(objs.Secrets, &core.Secret{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
			ObjectMeta: metav1.ObjectMeta{Name: copyName, Namespace: in.Namespace, Labels: lbl},
			Type:       core.SecretTypeOpaque,
			StringData: m.secretData(),
		})
		return copyName
	}

	etcd := etcdFromConfig(cfg)
	meta := map[string]any{
		"externallyManaged": true,
		"endpoints":         toAnySlice(etcdEndpoints(in, etcd.Endpoints)),
		"rootPath":          etcd.RootPath,
	}
	if in.EtcdAuthSecret != "" {
		meta["authSecret"] = map[string]any{"name": in.EtcdAuthSecret}
	}
	if in.EtcdTLS != nil {
		meta["clientTLSSecret"] = map[string]any{"name": secretFor(in.EtcdTLS, etcdTLSSecretName(in.Name))}
	}
	spec := map[string]any{
		"version":        in.Version,
		"deletionPolicy": "DoNotTerminate",
		"autoOps":        map[string]any{"disabled": true},
		"healthChecker":  map[string]any{"disableWriteCheck": true},
		"metaStorage":    meta,
		"objectStorage":  map[string]any{"configSecret": map[string]any{"name": objectStorageSecretName(in.Name)}},
		"configuration":  map[string]any{"secretName": configSecretName(in.Name)},
		"topology": map[string]any{
			"mode":        "Distributed",
			"distributed": distributedSpec(in.Source),
		},
	}
	if in.ObjStore != nil {
		spec["objectStorage"].(map[string]any)["tls"] = in.ObjStore.specTLS()
	}
	if svc := in.Source.Service; svc != nil && svc.Name == in.Name {
		if t := primaryServiceTemplate(*svc); t != nil {
			spec["serviceTemplates"] = []any{t}
		}
	}
	if in.DisableAuth {
		spec["disableSecurity"] = true
	} else {
		spec["authSecret"] = map[string]any{"name": authName}
	}
	if sa := chartServiceAccount(in.Source); sa != "" {
		// The pods keep the ServiceAccount they run as today, and with it the SCC
		// (for example anyuid) and other access granted to it.
		spec["podTemplate"] = map[string]any{"spec": map[string]any{"serviceAccountName": sa}}
	}
	if in.RestrictedSCC {
		spec["restrictedSCC"] = true
	}
	if t := in.TLS; t != nil {
		serverSecret := ""
		if !t.managed() {
			serverSecret = secretFor(t.Server, serverTLSSecretName(in.Name))
		}
		spec["tls"] = tlsSpec(t, serverSecret)
		if t.CASecret != "" {
			objs.Issuer = &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": certManagerGroup + "/v1",
				"kind":       "Issuer",
				"metadata": map[string]any{
					"name":      t.IssuerName,
					"namespace": in.Namespace,
					"labels":    map[string]any{LabelRelease: in.Release},
				},
				"spec": map[string]any{"ca": map[string]any{"secretName": t.CASecret}},
			}}
		}
	}
	objs.Milvus = &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "kubedb.com/v1alpha2",
		"kind":       "Milvus",
		"metadata": map[string]any{
			"name":        in.Name,
			"namespace":   in.Namespace,
			"labels":      map[string]any{LabelRelease: in.Release},
			"annotations": map[string]any{annOrphanOnDelete: "true"},
		},
		"spec": spec,
	}}
	return objs, nil
}

// distributedSpec stages every role at 0 replicas, with the chart's resources,
// node selector, tolerations and GPU count. A role with several workloads
// becomes node groups.
func distributedSpec(src *Source) map[string]any {
	out := map[string]any{}
	for _, role := range milvusRoles {
		var units []Unit
		for _, u := range src.Units {
			if u.Role == role {
				units = append(units, u)
			}
		}
		if len(units) == 0 {
			continue
		}
		if len(units) == 1 && units[0].Group == "" {
			node := nodeSpec(src.Templates[units[0].key()], src.Networks[units[0].key()])
			node["replicas"] = int64(0)
			out[role] = node
			continue
		}
		groups := make([]any, 0, len(units))
		for _, u := range units {
			g := nodeSpec(src.Templates[u.key()], src.Networks[u.key()])
			g["name"] = u.Group
			g["replicas"] = int64(0)
			groups = append(groups, g)
		}
		out[role] = map[string]any{"groups": groups}
	}
	return out
}

// Resources a KubeDB Milvus container takes from the chart as they are. GPUs
// go to the gpu field; SR-IOV and RDMA devices come from the network field.
func carriedResource(name core.ResourceName) bool {
	n := string(name)
	return name == core.ResourceCPU || name == core.ResourceMemory || name == core.ResourceEphemeralStorage ||
		strings.HasPrefix(n, core.ResourceHugePagesPrefix)
}

func gpuResource(name core.ResourceName) bool {
	return strings.HasSuffix(string(name), "/gpu")
}

func nodeSpec(t core.PodTemplateSpec, network map[string]any) map[string]any {
	node := map[string]any{}
	if network != nil {
		node["network"] = network
	}
	podSpec := map[string]any{}
	main := map[string]any{"name": milvusContainerName}
	c := milvusContainer(t)
	if c != nil {
		res := map[string]any{}
		var gpuName core.ResourceName
		var gpuCount int64
		for _, part := range []struct {
			key  string
			list core.ResourceList
		}{{"requests", c.Resources.Requests}, {"limits", c.Resources.Limits}} {
			m := map[string]any{}
			for _, n := range sortedResourceNames(part.list) {
				q := part.list[n]
				switch {
				case carriedResource(n):
					m[string(n)] = q.String()
				case gpuResource(n):
					gpuName, gpuCount = n, q.Value()
				}
			}
			if len(m) > 0 {
				res[part.key] = m
			}
		}
		if len(res) > 0 {
			main["resources"] = res
		}
		env, envFrom, _ := carriedEnv(t, network != nil)
		if len(env) > 0 {
			main["env"] = toMaps(env)
		}
		if len(envFrom) > 0 {
			main["envFrom"] = toMaps(envFrom)
		}
		if gpuCount > 0 {
			gpu := map[string]any{"count": gpuCount}
			if gpuName != "nvidia.com/gpu" {
				gpu["resourceName"] = string(gpuName)
			}
			node["gpu"] = gpu
		}
	}
	if len(main) > 1 {
		podSpec["containers"] = []any{main}
	}
	if len(t.Spec.NodeSelector) > 0 {
		ns := map[string]any{}
		for k, v := range t.Spec.NodeSelector {
			ns[k] = v
		}
		podSpec["nodeSelector"] = ns
	}
	podSpec["serviceAccountName"] = serviceAccountOf(t)
	if len(t.Spec.Tolerations) > 0 {
		tols := make([]any, 0, len(t.Spec.Tolerations))
		for _, tol := range t.Spec.Tolerations {
			b, _ := json.Marshal(tol)
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			tols = append(tols, m)
		}
		podSpec["tolerations"] = tols
	}
	if len(podSpec) > 0 {
		node["podTemplate"] = map[string]any{"spec": podSpec}
	}
	return node
}

// serviceAccountOf is the ServiceAccount a chart pod runs as.
func serviceAccountOf(t core.PodTemplateSpec) string {
	if t.Spec.ServiceAccountName != "" {
		return t.Spec.ServiceAccountName
	}
	if t.Spec.DeprecatedServiceAccount != "" {
		return t.Spec.DeprecatedServiceAccount
	}
	return "default"
}

// chartServiceAccount is the ServiceAccount of the chart's pods when they all
// share one, else "" (each role then keeps its own through its podTemplate).
func chartServiceAccount(src *Source) string {
	sa := ""
	for _, u := range src.Units {
		s := serviceAccountOf(src.Templates[u.key()])
		if sa != "" && s != sa {
			return ""
		}
		sa = s
	}
	return sa
}

func sortedResourceNames(l core.ResourceList) []core.ResourceName {
	out := make([]core.ResourceName, 0, len(l))
	for n := range l {
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func toAnySlice(in []string) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		out = append(out, s)
	}
	return out
}

// imageVersion splits a Milvus image into its version and whether it is a GPU
// build: "milvusdb/milvus:v2.6.15-gpu" -> ("2.6.15", true).
func imageVersion(image string) (string, bool, error) {
	if strings.Contains(image, "@") {
		return "", false, fmt.Errorf("image %s is pinned by digest; pass the version with --version", image)
	}
	i := strings.LastIndex(image, ":")
	if i < 0 || strings.Contains(image[i:], "/") {
		return "", false, fmt.Errorf("image %s has no tag; pass the version with --version", image)
	}
	tag := strings.TrimPrefix(image[i+1:], "v")
	gpu := strings.Contains(tag, "-gpu")
	ver, _, _ := strings.Cut(tag, "-")
	return ver, gpu, nil
}

// pickVersion returns the MilvusVersion for an image: same version, same GPU
// support, not deprecated.
func pickVersion(image string, versions []unstructured.Unstructured) (string, error) {
	ver, gpu, err := imageVersion(image)
	if err != nil {
		return "", err
	}
	var names []string
	for _, v := range versions {
		sv, _, _ := unstructured.NestedString(v.Object, "spec", "version")
		g, _, _ := unstructured.NestedBool(v.Object, "spec", "db", "gpu", "supported")
		dep, _, _ := unstructured.NestedBool(v.Object, "spec", "deprecated")
		if sv == ver && g == gpu && !dep {
			names = append(names, v.GetName())
		}
	}
	if len(names) == 0 {
		build := "CPU"
		if gpu {
			build = "GPU"
		}
		return "", fmt.Errorf("no MilvusVersion for %s (%s build of %s); install the KubeDB catalog that has it, or pass --version", image, build, ver)
	}
	sort.Strings(names)
	for _, n := range names { // prefer the canonical name
		if n == ver || n == ver+"-gpu" {
			return n, nil
		}
	}
	return names[0], nil
}

func etcdEndpoints(in renderInput, fromConfig []string) []string {
	if len(in.EtcdEndpoints) > 0 {
		return in.EtcdEndpoints
	}
	return fromConfig
}

// kubedbProxyPorts are the names KubeDB gives the client Service's ports.
var kubedbProxyPorts = map[int32]string{19530: "proxy", 9091: "metrics", 8080: "http"}

// primaryServiceTemplate keeps what the chart's client Service has beyond a
// plain ClusterIP Service: its type (LoadBalancer or NodePort), load balancer
// IP and source ranges, traffic policy, node ports and annotations. Without it
// the operator turns the taken-over Service into a ClusterIP Service, and
// clients outside the cluster lose their address.
func primaryServiceTemplate(svc core.Service) map[string]any {
	ann := map[string]any{}
	for k, v := range svc.Annotations {
		if k != "kubectl.kubernetes.io/last-applied-configuration" {
			ann[k] = v
		}
	}
	spec := map[string]any{}
	if svc.Spec.Type != "" && svc.Spec.Type != core.ServiceTypeClusterIP {
		spec["type"] = string(svc.Spec.Type)
	}
	if svc.Spec.LoadBalancerIP != "" {
		spec["loadBalancerIP"] = svc.Spec.LoadBalancerIP
	}
	if len(svc.Spec.LoadBalancerSourceRanges) > 0 {
		spec["loadBalancerSourceRanges"] = toAnySlice(svc.Spec.LoadBalancerSourceRanges)
	}
	if len(svc.Spec.ExternalIPs) > 0 {
		spec["externalIPs"] = toAnySlice(svc.Spec.ExternalIPs)
	}
	if svc.Spec.ExternalTrafficPolicy != "" {
		spec["externalTrafficPolicy"] = string(svc.Spec.ExternalTrafficPolicy)
	}
	var ports []any
	for _, p := range svc.Spec.Ports {
		name, ok := kubedbProxyPorts[p.Port]
		if !ok || p.NodePort == 0 {
			continue
		}
		ports = append(ports, map[string]any{"name": name, "port": int64(p.Port), "nodePort": int64(p.NodePort)})
	}
	if len(ports) > 0 {
		spec["ports"] = ports
	}
	if len(spec) == 0 && len(ann) == 0 {
		return nil
	}
	t := map[string]any{"alias": "primary", "spec": spec}
	if len(ann) > 0 {
		t["metadata"] = map[string]any{"annotations": ann}
	}
	return t
}
