package kube

import (
	"fmt"
	"path"
	"sort"
	"strconv"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/hatakasichess/eval-runner-k8s/internal/payload"
	"github.com/hatakasichess/eval-runner-k8s/internal/suite"
)

const (
	nobody = 65534

	// setupSeconds is the time for everything in a pod that is not a step of the task: pulling the images,
	// checking the network, unpacking the files.
	setupSeconds = 180

	// keepSeconds is how long a finished Job stays if the runner died and cannot remove it.
	keepSeconds = 600

	outMount    = "/out"
	reportMount = "/report"
	shimMount   = "/evr"
	shimPath    = shimMount + "/shim"
)

// Try is all that is needed to start one try.
type Try struct {
	Namespace string
	RunID     string
	Index     int // number of the attempt in the run
	Attempt   int // number of the attempt with this solution, from 1
	Number    int // number of the try of this attempt, from 1
	Task      suite.Task
	Solution  string
	ShimImage string
	Nonce     string

	RunArchive, GradeArchive []byte
}

// Name is the name of the Job.
func (t *Try) Name() string { return jobName(t.RunID, t.Index, t.Number) }

func (t *Try) labels() map[string]string {
	return map[string]string{
		LabelManaged:  ManagedBy,
		LabelRun:      t.RunID,
		LabelTask:     t.Task.Name,
		LabelSolution: t.Solution,
		LabelAttempt:  strconv.Itoa(t.Attempt),
		LabelTry:      strconv.Itoa(t.Number),
	}
}

// Folders gives every folder of a step a short name. In the archive the folder has this name, and the
// container mounts it from there. The result maps the path in the container to the name.
func Folders(targets []string) map[string]string {
	sorted := append([]string(nil), targets...)
	sort.Strings(sorted)
	names := make(map[string]string, len(sorted))
	for i, target := range sorted {
		names[target] = fmt.Sprintf("m%d", i)
	}
	return names
}

// Targets lists the folders that a step sees.
func Targets(files map[string]string, more ...string) []string {
	targets := append([]string(nil), more...)
	for target := range files {
		targets = append(targets, target)
	}
	return targets
}

// ConfigMaps holds the archives. The solution's step never mounts them: only the setup step does.
func (t *Try) ConfigMaps(owner metav1.OwnerReference) []*corev1.ConfigMap {
	var maps []*corev1.ConfigMap
	immutable := true
	for step, archive := range map[string][]byte{StepRun: t.RunArchive, StepGrade: t.GradeArchive} {
		for i, part := range payload.Split(archive) {
			maps = append(maps, &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:            t.partName(step, i),
					Namespace:       t.Namespace,
					Labels:          t.labels(),
					OwnerReferences: []metav1.OwnerReference{owner},
				},
				Immutable:  &immutable,
				BinaryData: map[string][]byte{"part": part},
			})
		}
	}
	return maps
}

func (t *Try) partName(step string, i int) string { return fmt.Sprintf("%s-%s-%d", t.Name(), step, i) }

// Job describes the pod. It is created suspended, so that the ConfigMaps can belong to it before it starts:
// when the Job goes, Kubernetes removes them too.
func (t *Try) Job() *batchv1.Job {
	run, grade := t.Task.Run, t.Task.Grade
	deadline := setupSeconds + run.Seconds + grade.Seconds

	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: t.Name(), Namespace: t.Namespace, Labels: t.labels()},
		Spec: batchv1.JobSpec{
			Suspend: ptr(true),
			// Kubernetes must not repeat anything by itself: only the runner knows whether a failure is the
			// fault of the solution.
			BackoffLimit:            ptr(int32(0)),
			TTLSecondsAfterFinished: ptr(int32(keepSeconds)),
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: t.labels()},
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyNever,
					// The limit is on the pod and not on the Job: a Job that runs out of time deletes its pod,
					// and with it the reason.
					ActiveDeadlineSeconds:         ptr(deadline),
					TerminationGracePeriodSeconds: ptr(int64(1)),
					AutomountServiceAccountToken:  ptr(false),
					EnableServiceLinks:            ptr(false),
					SecurityContext: &corev1.PodSecurityContext{
						RunAsNonRoot:   ptr(true),
						RunAsUser:      ptr(int64(nobody)),
						RunAsGroup:     ptr(int64(nobody)),
						FSGroup:        ptr(int64(nobody)),
						SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
					},
					Volumes:        t.volumes(),
					InitContainers: []corev1.Container{t.setupContainer(), t.runContainer()},
					Containers:     []corev1.Container{t.gradeContainer()},
				},
			},
		},
	}
}

func (t *Try) volumes() []corev1.Volume {
	parts := &corev1.ProjectedVolumeSource{}
	for _, step := range []struct {
		name    string
		archive []byte
	}{{StepRun, t.RunArchive}, {StepGrade, t.GradeArchive}} {
		for i := range payload.Split(step.archive) {
			parts.Sources = append(parts.Sources, corev1.VolumeProjection{ConfigMap: &corev1.ConfigMapProjection{
				LocalObjectReference: corev1.LocalObjectReference{Name: t.partName(step.name, i)},
				Items:                []corev1.KeyToPath{{Key: "part", Path: fmt.Sprintf("%s/%03d", step.name, i)}},
			}})
		}
	}

	// Everything that the solution can write to is in memory and has a size. A volume on the disk that grows
	// over its limit gets the whole pod evicted, which looks like a problem of the cluster.
	scratch := resource.MustParse(t.Task.Run.Scratch)
	outSize := *resource.NewQuantity(2*t.Task.Run.MaxOutputBytes+64<<10, resource.BinarySI)
	return []corev1.Volume{
		{Name: "payload", VolumeSource: corev1.VolumeSource{Projected: parts}},
		{Name: "shim", VolumeSource: onDisk()},
		{Name: "run-files", VolumeSource: onDisk()},
		{Name: "grade-files", VolumeSource: onDisk()},
		{Name: "run-tmp", VolumeSource: inMemory(scratch)},
		{Name: "out", VolumeSource: inMemory(outSize)},
		{Name: "grade-tmp", VolumeSource: inMemory(resource.MustParse("64Mi"))},
		{Name: "report", VolumeSource: inMemory(resource.MustParse("1Mi"))},
	}
}

func (t *Try) setupContainer() corev1.Container {
	return corev1.Container{
		Name:            StepSetup,
		Image:           t.ShimImage,
		ImagePullPolicy: corev1.PullIfNotPresent,
		Command:         []string{"/shim", "setup"},
		SecurityContext: locked(),
		Resources:       limits("500m", "64Mi"),
		VolumeMounts: []corev1.VolumeMount{
			{Name: "payload", MountPath: "/payload", ReadOnly: true},
			{Name: "shim", MountPath: shimMount},
			{Name: "run-files", MountPath: "/run-files"},
			{Name: "grade-files", MountPath: "/grade-files"},
		},
	}
}

// runContainer executes the solution. It gets nothing that belongs to the grader: neither the files, nor the
// nonce, nor the folder of the report.
func (t *Try) runContainer() corev1.Container {
	run := t.Task.Run
	scratch := resource.MustParse(run.Scratch)
	maxFile := max(scratch.Value(), run.MaxOutputBytes)
	container := corev1.Container{
		Name:            StepRun,
		Image:           run.Image,
		ImagePullPolicy: corev1.PullIfNotPresent,
		Command: append([]string{
			shimPath, "run",
			"--out", outMount,
			"--seconds", strconv.FormatInt(run.Seconds, 10),
			"--max-output", strconv.FormatInt(run.MaxOutputBytes, 10),
			"--max-file", strconv.FormatInt(maxFile, 10),
			"--",
		}, run.Command...),
		WorkingDir:      run.Workdir,
		SecurityContext: locked(),
		Resources:       limits(run.CPU, run.Memory),
		VolumeMounts: []corev1.VolumeMount{
			{Name: "shim", MountPath: shimMount, ReadOnly: true},
			{Name: "run-tmp", MountPath: "/tmp"},
			{Name: "out", MountPath: outMount},
		},
	}
	container.VolumeMounts = append(container.VolumeMounts,
		mounts("run-files", Folders(Targets(run.Files, run.SolutionPath)))...)
	return container
}

func (t *Try) gradeContainer() corev1.Container {
	grade := t.Task.Grade
	container := corev1.Container{
		Name:            StepGrade,
		Image:           grade.Image,
		ImagePullPolicy: corev1.PullIfNotPresent,
		Command: append([]string{
			shimPath, "grade",
			"--seconds", strconv.FormatInt(grade.Seconds, 10),
			"--report", path.Join(reportMount, "report.json"),
			"--",
		}, grade.Command...),
		WorkingDir: grade.Workdir,
		Env: []corev1.EnvVar{
			{Name: "EVAL_NONCE", Value: t.Nonce},
			{Name: "EVAL_OUT", Value: outMount},
			{Name: "EVAL_REPORT", Value: path.Join(reportMount, "report.json")},
		},
		SecurityContext: locked(),
		Resources:       limits(grade.CPU, grade.Memory),
		VolumeMounts: []corev1.VolumeMount{
			{Name: "shim", MountPath: shimMount, ReadOnly: true},
			{Name: "grade-tmp", MountPath: "/tmp"},
			{Name: "out", MountPath: outMount, ReadOnly: true},
			{Name: "report", MountPath: reportMount},
		},
	}
	container.VolumeMounts = append(container.VolumeMounts, mounts("grade-files", Folders(Targets(grade.Files)))...)
	return container
}

func mounts(volume string, folders map[string]string) []corev1.VolumeMount {
	var list []corev1.VolumeMount
	for target, name := range folders {
		list = append(list, corev1.VolumeMount{Name: volume, MountPath: target, SubPath: name, ReadOnly: true})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].MountPath < list[j].MountPath })
	return list
}

func locked() *corev1.SecurityContext {
	return &corev1.SecurityContext{
		AllowPrivilegeEscalation: ptr(false),
		ReadOnlyRootFilesystem:   ptr(true),
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
	}
}

// limits asks for as much as it allows: a solution must not be slower because a neighbour uses its CPU.
func limits(cpu, memory string) corev1.ResourceRequirements {
	list := corev1.ResourceList{
		corev1.ResourceCPU:    resource.MustParse(cpu),
		corev1.ResourceMemory: resource.MustParse(memory),
	}
	return corev1.ResourceRequirements{Limits: list, Requests: list}
}

func onDisk() corev1.VolumeSource {
	return corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}
}

func inMemory(size resource.Quantity) corev1.VolumeSource {
	return corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{Medium: corev1.StorageMediumMemory, SizeLimit: &size}}
}

func ptr[T any](value T) *T { return &value }
