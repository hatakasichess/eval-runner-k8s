//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// probe is Python code that tries to connect to each target and prints what happened, as one line of JSON.
const probe = `
import json, os, socket, sys

def connect(host, port):
    s = socket.socket()
    s.settimeout(2)
    try:
        s.connect((host, port))
        return "open"
    except socket.timeout:
        return "timeout"
    except OSError as error:
        return type(error).__name__

result = {"net " + name: connect(host, port) for name, (host, port) in json.loads(TARGETS).items()}
`

const inspect = `
def attempt(action):
    try:
        return repr(action())
    except OSError as error:
        return type(error).__name__

def status(key):
    return next(line.split(None, 1)[1].strip() for line in open("/proc/self/status") if line.startswith(key + ":"))

result["uid"] = os.getuid()
result["capabilities"] = status("CapEff")
result["no new privileges"] = status("NoNewPrivs")
result["seccomp"] = status("Seccomp")
result["write to the root"] = attempt(lambda: open("/x", "w"))
result["write to the solution"] = attempt(lambda: open("/solution/main.py", "a"))
result["write to the shim"] = attempt(lambda: open("/evr/shim", "a"))
result["write to /tmp"] = attempt(lambda: open("/tmp/x", "w").write("x"))
result["token"] = attempt(lambda: os.listdir("/var/run/secrets/kubernetes.io"))
result["hidden files"] = [p for p in ("/grader", "/payload", "/grade-files", "/report") if os.path.exists(p)]
result["nonce"] = "EVAL_NONCE" in os.environ
result["processes"] = sorted(int(p) for p in os.listdir("/proc") if p.isdigit())
print(json.dumps(result))
`

// control starts a server and a client in a namespace without any policy. What the client can reach there, the
// solution must not reach. Without this, a typo in an address would look like good isolation.
func control(t *testing.T, api kubernetes.Interface) (targets map[string][2]any) {
	t.Helper()
	ctx := context.Background()
	name := controlNamespace(t, api, "eval-control-")
	server := simplePod("server", "import http.server\nhttp.server.test(port=8000, bind='0.0.0.0')")
	if _, err := api.CoreV1().Pods(name).Create(ctx, server, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	var running *corev1.Pod
	eventually(t, "the server is not running", 2*time.Minute, func() bool {
		running, _ = api.CoreV1().Pods(name).Get(ctx, "server", metav1.GetOptions{})
		return running != nil && running.Status.Phase == corev1.PodRunning && running.Status.PodIP != ""
	})
	time.Sleep(2 * time.Second) // until Python listens
	kubernetesService, err := api.CoreV1().Services("default").Get(ctx, "kubernetes", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	dns, err := api.CoreV1().Services("kube-system").Get(ctx, "kube-dns", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	targets = map[string][2]any{
		"another pod":  {running.Status.PodIP, 8000},
		"API server":   {kubernetesService.Spec.ClusterIP, 443},
		"cluster DNS":  {dns.Spec.ClusterIP, 53},
		"kubelet":      {running.Status.HostIP, 10250},
		"the internet": {"1.1.1.1", 443},
	}

	client := simplePod("client", "TARGETS = "+quoted(t, targets)+probe+"\nprint(json.dumps(result))")
	if _, err := api.CoreV1().Pods(name).Create(ctx, client, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the client has not ended", 2*time.Minute, func() bool {
		pod, err := api.CoreV1().Pods(name).Get(ctx, "client", metav1.GetOptions{})
		return err == nil && pod.Status.Phase == corev1.PodSucceeded
	})
	log, err := api.CoreV1().Pods(name).GetLogs("client", &corev1.PodLogOptions{}).DoRaw(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var reached map[string]string
	if err := json.Unmarshal(log, &reached); err != nil {
		t.Fatalf("%v: %s", err, log)
	}
	t.Logf("without a policy: %v", reached)
	for target := range targets {
		if reached["net "+target] != "open" {
			t.Errorf("without a policy, %s should be open: %s", target, reached["net "+target])
		}
	}
	return targets
}

func controlNamespace(t *testing.T, api kubernetes.Interface, prefix string) string {
	t.Helper()
	made, err := api.CoreV1().Namespaces().Create(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{GenerateName: prefix}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = api.CoreV1().Namespaces().Delete(context.Background(), made.Name, metav1.DeleteOptions{}) })
	return made.Name
}

func simplePod(name, code string) *corev1.Pod {
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: corev1.PodSpec{
		RestartPolicy:                 corev1.RestartPolicyNever,
		TerminationGracePeriodSeconds: new(int64),
		Containers:                    []corev1.Container{{Name: "main", Image: python, Command: []string{"python", "-c", code}}},
	}}
}

// quoted makes a Python string with the JSON of a value.
func quoted(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return "'" + string(data) + "'"
}

func suiteWith(t *testing.T, code string) string {
	t.Helper()
	dir := t.TempDir()
	grader, err := filepath.Abs("testdata/grader")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "solution", "main.py"), code)
	write(t, filepath.Join(dir, "suite.yaml"), fmt.Sprintf(`
name: isolation
tasks:
  - name: isolation
    run: {image: "%[1]s", command: [python, -I, /solution/main.py], cpu: 250m, memory: 64Mi, seconds: 40}
    grade: {image: "%[1]s", command: [python, /grader/grade.py], files: {/grader: "%[2]s"}, cpu: 250m, memory: 64Mi}
solutions:
  - {task: isolation, name: probe, dir: solution, expect: fail, expectReason: wrong-answer}
`, python, grader))
	return filepath.Join(dir, "suite.yaml")
}

func TestIsolation(t *testing.T) {
	t.Parallel()
	targets := control(t, admin(t))
	s := start(t, suiteWith(t, "TARGETS = "+quoted(t, targets)+probe+inspect))
	s.wait(0)
	log := s.log("isolation/probe.1.try1.run.log")
	_, after, _ := strings.Cut(log, "bytes\n")
	line, _, _ := strings.Cut(after, "\n")
	var got map[string]any
	if err := json.Unmarshal([]byte(line), &got); err != nil {
		t.Fatalf("%v: %s", err, log)
	}
	t.Logf("in the solution's container: %v", got)
	for target := range targets {
		if got["net "+target] != "timeout" {
			t.Errorf("%s: %v", target, got["net "+target])
		}
	}
	for key, want := range map[string]string{
		"uid":                   "65534",
		"capabilities":          "0000000000000000",
		"no new privileges":     "1",
		"seccomp":               "2",
		"write to the root":     "OSError",
		"write to the solution": "OSError",
		"write to the shim":     "OSError",
		"write to /tmp":         "1",
		"token":                 "FileNotFoundError",
		"hidden files":          "[]",
		"nonce":                 "false",
	} {
		text, _ := json.Marshal(got[key])
		if strings.Trim(string(text), `"`) != want {
			t.Errorf("%s: %s, want %s", key, text, want)
		}
	}
}

// In a namespace without a policy the solution must not start at all.
func TestOpenNetworkIsRefused(t *testing.T) {
	t.Parallel()
	api := admin(t)
	name := controlNamespace(t, api, "eval-open-")
	s := &session{t: t, out: t.TempDir()}
	s.cmd = runnerCommand(s, suiteWith(t, "print(5)"), "--namespace", name, "--retries", "0")
	if err := s.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	a := s.wait(2).Attempts[0]
	if a.Verdict != "error" || a.Reason != "network-open" {
		t.Errorf("%s, %s", a.Verdict, a.Reason)
	}
	if _, started := a.Tries[0].Steps["run"]; started {
		t.Error("the solution was started")
	}
}

func TestRunnerHasFewRights(t *testing.T) {
	t.Parallel()
	restricted := config(t)
	restricted.Impersonate = rest.ImpersonationConfig{UserName: runnerUser}
	api := kubernetes.NewForConfigOrDie(restricted)
	ctx, all := context.Background(), metav1.ListOptions{}

	_, secrets := api.CoreV1().Secrets(namespace).List(ctx, all)
	_, elsewhere := api.CoreV1().Pods("kube-system").List(ctx, all)
	_, direct := api.CoreV1().Pods(namespace).Create(ctx, simplePod("x", ""), metav1.CreateOptions{})
	policy := api.NetworkingV1().NetworkPolicies(namespace).Delete(ctx, "deny-all", metav1.DeleteOptions{})
	for what, err := range map[string]error{"read secrets": secrets, "see other namespaces": elsewhere, "start a pod without a Job": direct, "delete the policy": policy} {
		if !apierrors.IsForbidden(err) {
			t.Errorf("the runner can %s: %v", what, err)
		}
	}
}

// Even an administrator cannot start a pod in this namespace that is not locked down.
func TestNamespaceRefusesOpenPods(t *testing.T) {
	t.Parallel()
	_, err := admin(t).CoreV1().Pods(namespace).Create(context.Background(), simplePod("open", ""), metav1.CreateOptions{DryRun: []string{metav1.DryRunAll}})
	if !apierrors.IsForbidden(err) || !strings.Contains(err.Error(), "PodSecurity") {
		t.Errorf("got %v", err)
	}
}
