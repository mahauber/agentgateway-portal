package focusexport

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"sigs.k8s.io/yaml"
)

type ruleSpec struct {
	Groups []struct {
		Name  string `json:"name"`
		Rules []struct {
			Alert       string            `json:"alert"`
			Expr        string            `json:"expr"`
			Labels      map[string]string `json:"labels"`
			Annotations map[string]string `json:"annotations,omitempty"`
		} `json:"rules"`
	} `json:"groups"`
}

func readRules(t *testing.T) ruleSpec {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join(exportDir, "prometheusrule.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	var object struct {
		Spec ruleSpec `json:"spec"`
	}
	if err := yaml.Unmarshal(raw, &object); err != nil {
		t.Fatal(err)
	}

	return object.Spec
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()

	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func series(name, labels, values string) map[string]string {
	return map[string]string{"series": name + `{namespace="finops", ` + labels + `}`, "values": values}
}

func job(name, scrapedFrom, startTime, failed string) []any {
	labels := `job_name="` + name + `", instance="` + scrapedFrom + `"`

	return []any{
		series("kube_job_status_start_time", labels, startTime),
		series("kube_job_failed", labels+`, condition="true"`, failed),
	}
}

func expect(alert, at string, firing bool) map[string]any {
	alerts := []any{}
	if firing {
		alerts = append(alerts, map[string]any{"exp_labels": map[string]string{"severity": "warning", "namespace": "finops"}})
	}

	return map[string]any{"eval_time": at, "alertname": alert, "exp_alerts": alerts}
}

func TestPrometheusRule(t *testing.T) {
	t.Parallel()

	promtool, err := exec.LookPath("promtool")
	if err != nil {
		t.Skip("promtool missing: run the tests through mise, for example with `mise run test`")
	}

	dir := t.TempDir()
	spec := readRules(t)
	writeJSON(t, filepath.Join(dir, "rules.json"), spec)

	for _, g := range spec.Groups {
		for i := range g.Rules {
			g.Rules[i].Annotations = nil
		}
	}

	writeJSON(t, filepath.Join(dir, "bare.json"), spec)

	const (
		failed  = "FocusExportFailed"
		overdue = "FocusExportOverdue"
		cronJob = `cronjob="focus-export"`
	)

	born := series("kube_cronjob_created", cronJob, "0x60")
	success := func(values string) any { return series("kube_cronjob_status_last_successful_time", cronJob, values) }
	test := func(name string, input, want []any) any {
		return map[string]any{"name": name, "interval": "1h", "input_series": input, "alert_rule_test": want}
	}

	writeJSON(t, filepath.Join(dir, "test.json"), map[string]any{
		"rule_files":          []string{"bare.json"},
		"evaluation_interval": "10m",
		"tests": []any{
			test("a failure after a success, then a success, with two replicas of kube-state-metrics",
				append(append([]any{born, success("3600x47 172800x12")},
					job("focus-export-2", "a", "_x23 90000x36", "_x23 1x36")...), job("focus-export-2", "b", "_x23 90000x36", "_x23 1x36")...),
				[]any{
					expect(failed, "20h", false), expect(failed, "26h", true), expect(failed, "47h", true), expect(failed, "50h", false),
					expect(overdue, "36h", false), expect(overdue, "38h", true), expect(overdue, "50h", false),
				}),
			test("the first run failed and none ever succeeded",
				append([]any{born}, job("focus-export-1", "a", "_x3 10800x50", "_x3 1x50")...),
				[]any{
					expect(failed, "2h", false), expect(failed, "5h", true),
					expect(overdue, "35h", false), expect(overdue, "37h", true),
				}),
			test("no run ever started", []any{born}, []any{expect(failed, "37h", false), expect(overdue, "37h", true)}),
			test("a failed Job of another CronJob",
				append([]any{born, success("0+3600x60")}, job("focus-exporter-1", "a", "10800x50", "1x50")...),
				[]any{expect(failed, "1h", false), expect(overdue, "50h", false)}),
		},
	})

	for _, args := range [][]string{{"check", "rules", "rules.json"}, {"test", "rules", "test.json"}} {
		cmd := exec.CommandContext(t.Context(), promtool, args...)
		cmd.Dir = dir

		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("promtool %v: %v\n%s", args, err, out)
		}
	}
}
