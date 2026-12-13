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

	core "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Environment variables a chart uses to hand Milvus its credentials instead of
// writing them into milvus.yaml. Milvus maps any variable to a config key.
var (
	envObjectStorageAccessKey = []string{"MINIO_ACCESS_KEY_ID", "MINIO_ACCESS_KEY"}
	envObjectStorageSecretKey = []string{"MINIO_SECRET_ACCESS_KEY", "MINIO_SECRET_KEY"}
	envEtcdUser               = []string{"ETCD_AUTH_USERNAME"}
	envEtcdPassword           = []string{"ETCD_AUTH_PASSWORD"}
)

func etcdAuthSecretName(name string) string { return name + "-etcd-auth" }

// envValue resolves the first of names set on the Milvus container of t: a
// literal value, or a key of a Secret or ConfigMap. found is false when none is set.
func (c *cluster) envValue(ctx context.Context, t core.PodTemplateSpec, names ...string) (value string, found bool, err error) {
	ct := milvusContainer(t)
	if ct == nil {
		return "", false, nil
	}
	for _, n := range names {
		for _, e := range ct.Env {
			if e.Name != n {
				continue
			}
			if e.ValueFrom == nil {
				return e.Value, true, nil
			}
			if r := e.ValueFrom.SecretKeyRef; r != nil {
				s, err := c.kube.CoreV1().Secrets(c.ns).Get(ctx, r.Name, metav1.GetOptions{})
				if err != nil {
					return "", true, fmt.Errorf("environment variable %s: %w", n, err)
				}
				v, ok := s.Data[r.Key]
				if !ok {
					return "", true, fmt.Errorf("environment variable %s: Secret %s has no key %s", n, r.Name, r.Key)
				}
				return string(v), true, nil
			}
			if r := e.ValueFrom.ConfigMapKeyRef; r != nil {
				cm, err := c.kube.CoreV1().ConfigMaps(c.ns).Get(ctx, r.Name, metav1.GetOptions{})
				if err != nil {
					return "", true, fmt.Errorf("environment variable %s: %w", n, err)
				}
				return cm.Data[r.Key], true, nil
			}
			return "", false, nil // a field reference: no fixed value
		}
	}
	return "", false, nil
}

// objectStorageKeysFromEnv fills minio.accessKeyID and minio.secretAccessKey
// from the chart's environment when the config leaves them empty, so the
// operator (and its object storage check) gets the keys Milvus uses today.
func (c *cluster) objectStorageKeysFromEnv(ctx context.Context, src *Source, cfg map[string]any, fs *findings) error {
	t := src.Templates[src.firstUnit(roleProxy).key()]
	ak, okA, err := c.envValue(ctx, t, envObjectStorageAccessKey...)
	if err != nil {
		return err
	}
	sk, okS, err := c.envValue(ctx, t, envObjectStorageSecretKey...)
	if err != nil {
		return err
	}
	if !okA || !okS || ak == "" || sk == "" {
		return nil
	}
	minio, ok := cfg["minio"].(map[string]any)
	if !ok {
		minio = map[string]any{}
		cfg["minio"] = minio
	}
	minio["accessKeyID"], minio["secretAccessKey"] = ak, sk
	fs.infof("object storage keys taken from the proxy's environment (%s, %s)", envObjectStorageAccessKey[0], envObjectStorageSecretKey[0])
	return nil
}

// etcdAuthFromEnv builds a basic-auth Secret for the etcd root user from the
// chart's environment. It returns nil when the chart does not set both.
func (c *cluster) etcdAuthFromEnv(ctx context.Context, src *Source, ns, name, release string) (*core.Secret, error) {
	t := src.Templates[src.firstUnit(roleProxy).key()]
	user, okU, err := c.envValue(ctx, t, envEtcdUser...)
	if err != nil {
		return nil, err
	}
	pass, okP, err := c.envValue(ctx, t, envEtcdPassword...)
	if err != nil {
		return nil, err
	}
	if !okU || !okP || user == "" || pass == "" {
		return nil, nil
	}
	return &core.Secret{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{Name: etcdAuthSecretName(name), Namespace: ns, Labels: map[string]string{LabelRelease: release}},
		Type:       core.SecretTypeBasicAuth,
		StringData: map[string]string{core.BasicAuthUsernameKey: user, core.BasicAuthPasswordKey: pass},
	}, nil
}
