package chart

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestPrometheusRule(t *testing.T) {
	t.Parallel()

	promtool, err := exec.LookPath("promtool")
	if err != nil {
		t.Skip("promtool missing: run the tests through mise, for example with `mise run test`")
	}

	const ns = "portal"

	if objs := render(t, ns); len(objs) == 0 || kindCount(objs, "PrometheusRule") != 0 {
		t.Fatalf("the default values render %d PrometheusRules, want none", kindCount(objs, "PrometheusRule"))
	}

	objs := render(t, ns, "--set", "prometheusRule.enabled=true", "--show-only", "templates/prometheusrule.yaml")
	if len(objs) != 1 || objs[0].GetKind() != "PrometheusRule" {
		t.Fatalf("rendered %d objects, want the PrometheusRule", len(objs))
	}

	var rule struct {
		Spec struct {
			Groups []struct {
				Rules []struct {
					Annotations map[string]string `json:"annotations"`
				} `json:"rules"`
			} `json:"groups"`
		} `json:"spec"`
	}

	raw, err := json.Marshal(objs[0].Object)
	if err != nil {
		t.Fatal(err)
	}

	if err := json.Unmarshal(raw, &rule); err != nil || len(rule.Spec.Groups) != 1 || len(rule.Spec.Groups[0].Rules) != 1 {
		t.Fatalf("the PrometheusRule %s has not one group with one rule: %v", raw, err)
	}

	annotations := rule.Spec.Groups[0].Rules[0].Annotations

	dir := t.TempDir()
	writeJSON(t, filepath.Join(dir, "rules.json"), objs[0].Object["spec"])

	series := func(job, values string) map[string]any {
		return map[string]any{
			"series": `journal_records_unpriced_total{namespace="` + ns + `", job="` + job + `", pod="` + job + `-0"}`,
			"values": values,
		}
	}
	alert := func(at string, firing bool) map[string]any {
		var alerts []any
		if firing {
			alerts = append(alerts, map[string]any{
				"exp_labels": map[string]any{
					"severity": "warning", "namespace": ns, "job": release + "-metrics",
				},
				"exp_annotations": annotations,
			})
		}

		return map[string]any{"eval_time": at, "alertname": "AgentgatewayPortalUnpricedCalls", "exp_alerts": alerts}
	}

	writeJSON(t, filepath.Join(dir, "test.json"), map[string]any{
		"rule_files":          []string{"rules.json"},
		"evaluation_interval": "1m",
		"tests": []any{
			map[string]any{
				"interval": "1m",
				"input_series": []any{
					series(release+"-metrics", "0x10 1x50"),
					series("other-metrics", "0 1+1x60"),
				},
				"alert_rule_test": []any{
					alert("9m", false),
					alert("13m", false),
					alert("17m", true),
					alert("24m", true),
					alert("30m", false),
				},
			},
			map[string]any{
				"interval":     "1m",
				"input_series": []any{series(release+"-metrics", "0x60")},
				"alert_rule_test": []any{
					alert("30m", false),
				},
			},
		},
	})

	var out bytes.Buffer

	check := exec.CommandContext(t.Context(), promtool, "check", "rules", "rules.json")
	check.Dir, check.Stdout, check.Stderr = dir, &out, &out

	if err := check.Run(); err != nil {
		t.Fatalf("promtool check rules: %v\n%s", err, out.String())
	}

	out.Reset()

	run := exec.CommandContext(t.Context(), promtool, "test", "rules", "test.json")
	run.Dir, run.Stdout, run.Stderr = dir, &out, &out

	if err := run.Run(); err != nil {
		t.Fatalf("promtool test rules: %v\n%s", err, out.String())
	}
}

func kindCount(objs []*unstructured.Unstructured, kind string) int {
	n := 0

	for _, o := range objs {
		if o.GetKind() == kind {
			n++
		}
	}

	return n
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
