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
	"regexp"
	"strconv"
	"time"

	api "kubedb.dev/apimachinery/apis/kubedb/v1"

	batch "k8s.io/api/batch/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kmapi "kmodules.xyz/client-go/api/v1"
	ofst "kmodules.xyz/offshoot-api/api/v1"
	"kubestash.dev/apimachinery/apis"
	stashcoreapi "kubestash.dev/apimachinery/apis/core/v1alpha1"
)

type Accessor interface {
	GetObjectMeta() metav1.ObjectMeta
	GetConsumers() *api.AllowedConsumers
}

type ListAccessor interface {
	GetItems() []Accessor
}

type FullBackupOptions struct {
	// +kubebuilder:default:=VolumeSnapshotter
	Driver apis.Driver `json:"driver"`
	// +optional
	Task *Task `json:"task,omitempty"`
	// +optional
	Scheduler *SchedulerOptions `json:"scheduler,omitempty"`
	// +optional
	ContainerRuntimeSettings *ofst.ContainerRuntimeSettings `json:"containerRuntimeSettings,omitempty"`
	// +optional
	JobTemplate *ofst.PodTemplateSpec `json:"jobTemplate,omitempty"`
	// +optional
	RetryConfig *stashcoreapi.RetryConfig `json:"retryConfig,omitempty"`
	// +optional
	// +kubebuilder:validation:XValidation:rule="self.matches('^([0-9]+(ns|us|ms|s|m|h))+$')",message="must be a Go duration such as 30s, 5m or 1h30m"
	Timeout *metav1.Duration `json:"timeout,omitempty"`
	// +optional
	SessionHistoryLimit int32 `json:"sessionHistoryLimit,omitempty"`
}

type ManifestBackupOptions struct {
	// +optional
	Scheduler *SchedulerOptions `json:"scheduler,omitempty"`
	// +optional
	ContainerRuntimeSettings *ofst.ContainerRuntimeSettings `json:"containerRuntimeSettings,omitempty"`
	// +optional
	JobTemplate *ofst.PodTemplateSpec `json:"jobTemplate,omitempty"`
	// +optional
	RetryConfig *stashcoreapi.RetryConfig `json:"retryConfig,omitempty"`
	// +optional
	// +kubebuilder:validation:XValidation:rule="self.matches('^([0-9]+(ns|us|ms|s|m|h))+$')",message="must be a Go duration such as 30s, 5m or 1h30m"
	Timeout *metav1.Duration `json:"timeout,omitempty"`
	// +optional
	SessionHistoryLimit int32 `json:"sessionHistoryLimit,omitempty"`
}

type LogBackupOptions struct {
	// +optional
	RuntimeSettings *ofst.RuntimeSettings `json:"runtimeSettings,omitempty"`

	// +optional
	ConfigSecret *GenericSecretReference `json:"configSecret,omitempty"`

	// RetentionPeriod is the retention policy to be used for Logs (i.e. '60d') means how long logs will be retained before being pruned.
	// The retention policy is expressed in the form of `XXu` where `XX` is a positive integer and `u` is in `[dwm]` - days, weeks, months, years.
	// time.RFC3339 We need to parse the time to RFC3339 format
	// When it is not set, the operator derives it from the archiver's RetentionPolicy: its maxRetentionPeriod
	// plus one full backup interval, rounded up to whole days. If that is not possible (for example, the
	// RetentionPolicy keeps Snapshots only by count), DefaultLogRetentionPeriod ("1y") is used.
	// +kubebuilder:validation:Pattern=^[1-9][0-9]*[dwmy]$
	// +optional
	RetentionPeriod string `json:"retentionPeriod,omitempty"`

	// RetentionSchedule defines the cron expression when the log retention (pruning) task will run.
	// Logs are pruned only when it runs, so they can be kept for up to RetentionPeriod plus one schedule interval.
	// Cron format, e.g. "0 0 * * *" (daily at 00:00, the default).
	// +kubebuilder:default="0 0 * * *"
	// +optional
	RetentionSchedule string `json:"retentionSchedule,omitempty"`

	// SuccessfulLogHistoryLimit defines the number of successful Logs backup status that the incremental snapshot will retain
	// The default value is 5.
	// +kubebuilder:default=5
	// +optional
	SuccessfulLogHistoryLimit int32 `json:"successfulLogHistoryLimit,omitempty"`

	// FailedLogHistoryLimit defines the number of failed Logs backup that the incremental snapshot will retain for debugging purposes.
	// The default value is 5.
	// +kubebuilder:default=5
	// +optional
	FailedLogHistoryLimit int32 `json:"failedLogHistoryLimit,omitempty"`

	// LogRetentionHistoryLimit defines the number of retention status the incremental snapshot will retain for debugging purposes.
	// The default value is 5.
	// +kubebuilder:default=5
	// +optional
	LogRetentionHistoryLimit int32 `json:"logRetentionHistoryLimit,omitempty"`

	// LogRotateInterval defines how often the archiver rotates the log file when new transactions exist.
	// Zero disables rotation.
	// The default value is 10m.
	// +kubebuilder:default="10m"
	// +optional
	// +kubebuilder:validation:XValidation:rule="self.matches('^([0-9]+(ns|us|ms|s|m|h))+$')",message="must be a Go duration such as 30s, 5m or 1h30m"
	LogRotateInterval *metav1.Duration `json:"logRotateInterval,omitempty"`

	// PushInterval defines how often the archiver pushes the closed log files to the backup storage.
	// The default value is 15s.
	// +kubebuilder:default="15s"
	// +optional
	// +kubebuilder:validation:XValidation:rule="self.matches('^([0-9]+(ns|us|ms|s|m|h))+$')",message="must be a Go duration such as 30s, 5m or 1h30m"
	PushInterval *metav1.Duration `json:"pushInterval,omitempty"`
}

// DefaultLogRetentionPeriod is the log retention period used when LogBackupOptions.RetentionPeriod is not set
// and the operator could not derive one from the archiver's RetentionPolicy.
const DefaultLogRetentionPeriod = "1y"

// ParseCutoffTimeFromPeriod returns the time before which logs are pruned for the given period.
// An empty period means DefaultLogRetentionPeriod.
func ParseCutoffTimeFromPeriod(period string, now time.Time) (time.Time, error) {
	if period == "" {
		period = DefaultLogRetentionPeriod
	}
	regexPolicy := regexp.MustCompile(`^([1-9][0-9]*)([dwmy])$`)
	unitFunc := map[string]func(int) time.Time{
		"d": func(v int) time.Time { return now.AddDate(0, 0, -v) },
		"w": func(v int) time.Time { return now.AddDate(0, 0, -v*7) },
		"m": func(v int) time.Time { return now.AddDate(0, -v, 0) },
		"y": func(v int) time.Time { return now.AddDate(-v, 0, 0) },
	}
	matches := regexPolicy.FindStringSubmatch(period)
	if len(matches) < 3 {
		return time.Time{}, fmt.Errorf("not a valid period")
	}
	value, err := strconv.Atoi(matches[1])
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid numeric value: %w", err)
	}
	return unitFunc[matches[2]](value), nil
}

type Task struct {
	Params *runtime.RawExtension `json:"params"`
}

type BackupStorage struct {
	Ref *kmapi.ObjectReference `json:"ref,omitempty"`
	// +optional
	SubDir string `json:"subDir,omitempty"`
}

type SchedulerOptions struct {
	Schedule string `json:"schedule"`
	// +optional
	ConcurrencyPolicy batch.ConcurrencyPolicy `json:"concurrencyPolicy,omitempty"`
	// +optional
	JobTemplate stashcoreapi.JobTemplate `json:"jobTemplate"`
	// +optional
	SuccessfulJobsHistoryLimit *int32 `json:"successfulJobsHistoryLimit,omitempty"`
	// +optional
	FailedJobsHistoryLimit *int32 `json:"failedJobsHistoryLimit,omitempty"`
}

type ArchiverDatabaseRef struct {
	Name      string `json:"name,omitempty"`
	Namespace string `json:"namespace,omitempty"`
}

type GenericSecretReference struct {
	// Name of the provider secret
	Name string `json:"name"`

	EnvToSecretKey map[string]string `json:"envToSecretKey"`
}

type ClickHouseFullBackupOptions struct {
	// +kubebuilder:default:=ClickHouseBackup
	Driver apis.Driver `json:"driver"`
	// +optional
	Task *Task `json:"task,omitempty"`
	// +optional
	Scheduler *SchedulerOptions `json:"scheduler,omitempty"`
	// +optional
	ContainerRuntimeSettings *ofst.ContainerRuntimeSettings `json:"containerRuntimeSettings,omitempty"`
	// +optional
	JobTemplate *ofst.PodTemplateSpec `json:"jobTemplate,omitempty"`
	// +optional
	RetryConfig *stashcoreapi.RetryConfig `json:"retryConfig,omitempty"`
	// +optional
	// +kubebuilder:validation:XValidation:rule="self.matches('^([0-9]+(ns|us|ms|s|m|h))+$')",message="must be a Go duration such as 30s, 5m or 1h30m"
	Timeout *metav1.Duration `json:"timeout,omitempty"`
	// +optional
	SessionHistoryLimit int32 `json:"sessionHistoryLimit,omitempty"`
}

type ClickHouseIncrementalBackupOptions struct {
	// +optional
	RuntimeSettings *ofst.RuntimeSettings `json:"runtimeSettings,omitempty"`

	// +optional
	ConfigSecret *GenericSecretReference `json:"configSecret,omitempty"`

	// RetentionPeriod is the retention policy to be used for Logs (i.e. '60d') means how long logs will be retained before being pruned.
	// The retention policy is expressed in the form of `XXu` where `XX` is a positive integer and `u` is in `[dwm]` - days, weeks, months, years.
	// time.RFC3339 We need to parse the time to RFC3339 format
	// +kubebuilder:validation:Pattern=^[1-9][0-9]*[dwmy]$
	// +kubebuilder:default="1y"
	// +optional
	RetentionPeriod string `json:"retentionPeriod,omitempty"`

	// RetentionSchedule defines the cron expression when the log retention (pruning) task will run.
	// Cron format, e.g. "0 0 1 * *" (monthly on the 1st at 12).
	// +kubebuilder:default="0 0 1 * *"
	// +optional
	RetentionSchedule string `json:"retentionSchedule,omitempty"`

	// SuccessfulLogHistoryLimit defines the number of successful Logs backup status that the incremental snapshot will retain
	// The default value is 5.
	// +kubebuilder:default=5
	// +optional
	SuccessfulLogHistoryLimit int32 `json:"successfulLogHistoryLimit,omitempty"`

	// FailedLogHistoryLimit defines the number of failed Logs backup that the incremental snapshot will retain for debugging purposes.
	// The default value is 5.
	// +kubebuilder:default=5
	// +optional
	FailedLogHistoryLimit int32 `json:"failedLogHistoryLimit,omitempty"`

	// LogRetentionHistoryLimit defines the number of retention status the incremental snapshot will retain for debugging purposes.
	// The default value is 5.
	// +kubebuilder:default=5
	// +optional
	LogRetentionHistoryLimit int32 `json:"logRetentionHistoryLimit,omitempty"`
}

type Neo4jFullBackupOptions struct {
	// Driver specifies the mechanism used to perform a full backup.
	// +kubebuilder:default:=Neo4jAdmin
	Driver apis.Driver `json:"driver"`

	// Task specifies the task configuration for a full backup.
	// +optional
	Task *Task `json:"task,omitempty"`

	// Scheduler specifies the scheduling configuration for full backups.
	// +optional
	Scheduler *SchedulerOptions `json:"scheduler,omitempty"`

	// ContainerRuntimeSettings specifies the runtime settings for the full backup containers.
	// +optional
	ContainerRuntimeSettings *ofst.ContainerRuntimeSettings `json:"containerRuntimeSettings,omitempty"`

	// JobTemplate specifies the pod template for a full backup job.
	// +optional
	JobTemplate *ofst.PodTemplateSpec `json:"jobTemplate,omitempty"`

	// RetryConfig specifies the retry policy for a failed full backup.
	// +optional
	RetryConfig *stashcoreapi.RetryConfig `json:"retryConfig,omitempty"`

	// Timeout specifies the maximum duration allowed for a full backup.
	// +optional
	Timeout *metav1.Duration `json:"timeout,omitempty"`

	// SessionHistoryLimit specifies the number of full backup session histories to retain.
	// +optional
	SessionHistoryLimit int32 `json:"sessionHistoryLimit,omitempty"`
}

type Neo4jDifferentialBackupOptions struct {
	// BackupInterval defines how frequently a differential backup is triggered.
	// +optional
	BackupInterval *metav1.Duration `json:"backupInterval,omitempty"`

	// Task specifies the task configuration for a differential backup.
	// +optional
	Task *Task `json:"task,omitempty"`

	// RuntimeSettings specifies the runtime settings for a differential backup.
	// +optional
	RuntimeSettings *ofst.RuntimeSettings `json:"runtimeSettings,omitempty"`

	// SuccessfulLogHistoryLimit defines the number of successful Logs backup status that the differential snapshot will retain
	// The default value is 5.
	// +kubebuilder:default=5
	// +optional
	SuccessfulLogHistoryLimit int32 `json:"successfulLogHistoryLimit,omitempty"`

	// FailedLogHistoryLimit defines the number of failed Logs backup that the differential snapshot will retain for debugging purposes.
	// The default value is 5.
	// +kubebuilder:default=5
	// +optional
	FailedLogHistoryLimit int32 `json:"failedLogHistoryLimit,omitempty"`
}
