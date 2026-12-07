package scripts_test

import (
	"os/exec"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// ciJob is the part of a job of ci.yml that TestCITestJobAggregates reads.
type ciJob struct {
	If              string            `yaml:"if"`
	Needs           []string          `yaml:"needs"`
	ContinueOnError any               `yaml:"continue-on-error"`
	Env             map[string]string `yaml:"env"`
	Steps           []struct {
		Run             string            `yaml:"run"`
		Env             map[string]string `yaml:"env"`
		ContinueOnError any               `yaml:"continue-on-error"`
	} `yaml:"steps"`
}

// The tests run in jobs of their own, side by side, and `test`, the check
// the merge queue requires, is the job that waits for all of them and
// fails unless every one succeeded: one that failed, was canceled or was
// skipped fails it (docs/design/ci-analysis.md §12.5, proposal 7). So
// the required check stays one, and passes only when every test ran and
// passed.
func TestCITestJobAggregates(t *testing.T) {
	t.Parallel()
	var ci struct {
		Jobs map[string]ciJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(read(t, ".github/workflows/ci.yml")), &ci); err != nil {
		t.Fatalf("ci.yml: %v", err)
	}
	test, ok := ci.Jobs["test"]
	if !ok {
		t.Fatal("ci.yml has no job named test, the check the merge queue requires")
	}
	// Every job that runs go test is one that test needs.
	var testJobs []string
	for name, j := range ci.Jobs {
		for _, s := range j.Steps {
			if name != "test" && strings.Contains(s.Run, "go test") {
				testJobs = append(testJobs, name)
				break
			}
		}
	}
	slices.Sort(testJobs)
	if len(testJobs) < 2 {
		t.Fatalf("ci.yml's jobs that run go test are %v, want the whole suite's and the run over HTTPS, each a job of its own", testJobs)
	}
	needs := slices.Sorted(slices.Values(test.Needs))
	if !slices.Equal(needs, testJobs) {
		t.Errorf("ci.yml's test job needs %v, want every job that runs go test: %v", needs, testJobs)
	}
	if !strings.Contains(test.If, "always()") {
		t.Errorf("ci.yml's test job runs if %q, want always(): it must run, and fail, when a job it needs failed or was canceled", test.If)
	}
	if test.ContinueOnError != nil {
		t.Errorf("ci.yml's test job has continue-on-error %v, want none", test.ContinueOnError)
	}
	if len(test.Steps) != 1 {
		t.Fatalf("ci.yml's test job has %d steps, want the one that checks the results", len(test.Steps))
	}
	step := test.Steps[0]
	if step.Env["NEEDS"] != "${{ toJSON(needs) }}" || step.ContinueOnError != nil {
		t.Fatalf("ci.yml's test job's step has NEEDS = %q and continue-on-error %v, want ${{ toJSON(needs) }} and none", step.Env["NEEDS"], step.ContinueOnError)
	}
	// The step itself: run as the runner would, on the results GitHub
	// gives it.
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq is not on PATH; the runner has it")
	}
	for _, tc := range []struct {
		needs string
		pass  bool
	}{
		{needs: `{"go-test":{"result":"success","outputs":{}},"e2e-https":{"result":"success","outputs":{}}}`, pass: true},
		{needs: `{"go-test":{"result":"success","outputs":{}},"e2e-https":{"result":"failure","outputs":{}}}`},
		{needs: `{"go-test":{"result":"cancelled","outputs":{}},"e2e-https":{"result":"success","outputs":{}}}`},
		{needs: `{"go-test":{"result":"success","outputs":{}},"e2e-https":{"result":"skipped","outputs":{}}}`},
		{needs: `{}`},
	} {
		cmd := exec.CommandContext(t.Context(), "bash", "-e", "-c", step.Run) //nolint:gosec // ci.yml's own step
		cmd.Env = []string{"NEEDS=" + tc.needs, "PATH=/usr/bin:/bin"}
		out, err := cmd.CombinedOutput()
		if (err == nil) != tc.pass {
			t.Errorf("the test job's step with needs %s: err = %v, want pass %t\n%s", tc.needs, err, tc.pass, out)
		}
	}
}
