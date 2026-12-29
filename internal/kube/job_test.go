package kube

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/hatakasichess/eval-runner-k8s/internal/payload"
	"github.com/hatakasichess/eval-runner-k8s/internal/suite"
)

func exampleTry() *Try {
	step := suite.Step{Image: "task:1", Command: []string{"python", "/judge/x.py"}, Seconds: 60, CPU: "1", Memory: "256Mi", Files: map[string]string{"/judge": "judge"}}
	grade := step
	grade.Image, grade.Files = "grader:1", map[string]string{"/grader": "grader", "/cases": "cases"}
	return &Try{
		Namespace: "evals", RunID: "261229-120000-abcd", Index: 12, Attempt: 3, Number: 2, Solution: "valid",
		Task:      suite.Task{Name: "add", Run: suite.Run{Step: step, SolutionPath: "/work", Scratch: "16Mi", MaxOutputBytes: 1000}, Grade: suite.Grade{Step: grade}},
		ShimImage: "shim:1", Nonce: "secret-nonce", RunArchive: []byte("run"), GradeArchive: make([]byte, payload.PartSize+1),
	}
}

func TestPodIsLocked(t *testing.T) {
	spec := exampleTry().Job().Spec.Template.Spec
	if *spec.AutomountServiceAccountToken || !*spec.SecurityContext.RunAsNonRoot || spec.SecurityContext.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Error("the pod is not locked")
	}
	if spec.RestartPolicy != corev1.RestartPolicyNever {
		t.Error("Kubernetes would start the solution again")
	}
	for _, c := range append(spec.InitContainers, spec.Containers...) {
		s := c.SecurityContext
		if *s.AllowPrivilegeEscalation || !*s.ReadOnlyRootFilesystem || len(s.Capabilities.Drop) != 1 || s.Capabilities.Drop[0] != "ALL" {
			t.Errorf("%s is not locked", c.Name)
		}
		if c.Resources.Limits.Cpu().IsZero() || c.Resources.Limits.Memory().IsZero() {
			t.Errorf("%s has no limits", c.Name)
		}
	}
}

func TestJobIsNotRepeatedByKubernetes(t *testing.T) {
	spec := exampleTry().Job().Spec
	if *spec.BackoffLimit != 0 || !*spec.Suspend || spec.ActiveDeadlineSeconds != nil {
		t.Errorf("%+v", spec)
	}
	if got := *spec.Template.Spec.ActiveDeadlineSeconds; got != setupSeconds+120 {
		t.Errorf("deadline %d", got)
	}
}

func TestSolutionSeesNothingOfTheGrader(t *testing.T) {
	spec := exampleTry().Job().Spec.Template.Spec
	run := spec.InitContainers[1]
	allowed := map[string]bool{"shim": true, "run-tmp": true, "out": true, "run-files": true}
	for _, mount := range run.VolumeMounts {
		if !allowed[mount.Name] {
			t.Errorf("the solution sees the volume %s", mount.Name)
		}
	}
	text, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(text), "secret-nonce") {
		t.Error("the solution sees the nonce")
	}

	volumes := map[string]corev1.Volume{}
	for _, volume := range spec.Volumes {
		volumes[volume.Name] = volume
	}
	for _, mount := range run.VolumeMounts {
		if dir := volumes[mount.Name].EmptyDir; !mount.ReadOnly && (dir == nil || dir.Medium != corev1.StorageMediumMemory || dir.SizeLimit == nil) {
			t.Errorf("the solution can fill the volume %s", mount.Name)
		}
	}
}

func TestGraderCannotChangeTheOutput(t *testing.T) {
	for _, mount := range exampleTry().Job().Spec.Template.Spec.Containers[0].VolumeMounts {
		if mount.Name == "out" && !mount.ReadOnly {
			t.Error("it can")
		}
	}
}

func TestConfigMapsMatchTheVolume(t *testing.T) {
	try := exampleTry()
	parts := map[string][]byte{}
	for _, m := range try.ConfigMaps(metav1.OwnerReference{Name: "job", UID: "1"}) {
		if len(m.OwnerReferences) != 1 || m.Labels[LabelRun] != try.RunID {
			t.Errorf("%s would stay behind", m.Name)
		}
		parts[m.Name] = m.BinaryData["part"]
	}
	joined := map[string][]byte{}
	for _, source := range try.Job().Spec.Template.Spec.Volumes[0].Projected.Sources {
		part, found := parts[source.ConfigMap.Name]
		if !found {
			t.Errorf("there is no ConfigMap %s", source.ConfigMap.Name)
		}
		step := strings.Split(source.ConfigMap.Items[0].Path, "/")[0]
		joined[step] = append(joined[step], part...)
	}
	if !bytes.Equal(joined[StepRun], try.RunArchive) || !bytes.Equal(joined[StepGrade], try.GradeArchive) {
		t.Error("the archives do not arrive complete")
	}
	if len(parts) != 3 {
		t.Errorf("%d ConfigMaps", len(parts))
	}
}
