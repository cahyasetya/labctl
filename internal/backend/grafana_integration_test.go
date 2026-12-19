//go:build integration

package backend

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cahyasetya/labctl/internal/catalog"
	"github.com/cahyasetya/labctl/internal/compose"
)

// Starts Grafana and then each service, one at a time, and checks that numbers
// from every node arrive and that every graph about it has some.
func TestGrafanaReadsEveryService(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	b := New()
	start := func(t *testing.T, s catalog.Service) {
		t.Helper()
		t.Cleanup(func() {
			if err := b.Reset(context.Background(), s); err != nil {
				t.Error("cleanup:", err)
			}
		})
		if err := b.Up(ctx, s); err != nil {
			t.Fatal(err)
		}
		for {
			got, err := b.Status(ctx, s)
			if err != nil {
				t.Fatal(err)
			}
			if got == compose.Ready {
				return
			}
			if got != compose.Starting {
				t.Fatalf("%s is %s", s.Name, got)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	services := map[string]catalog.Service{}
	for _, s := range catalog.All() {
		if s.ShellService == "" {
			s.ShellService = s.Name
		}
		s.Compose = bytes.Replace(s.Compose, []byte("name: labctl-"), []byte("name: labctl-gtest-"), 1)
		s.Name = "gtest-" + s.Name
		s.Port += 10000 // the usual ports may be in use
		services[strings.TrimPrefix(s.Name, "gtest-")] = s
	}
	// Grafana comes second, to see that it finds what already runs.
	first := services["redis"]
	start(t, first)
	start(t, services["grafana"])
	grafana := services["grafana"].Container()

	// query returns the labels of each result, through Grafana as a browser would.
	query := func(q string) (found []map[string]string, values []string) {
		t.Helper()
		out, err := exec.CommandContext(ctx, "docker", "exec", grafana, "curl", "-fsS",
			"localhost:3000/api/datasources/proxy/uid/prometheus/api/v1/query?query="+url.QueryEscape(q)).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", q, err, out)
		}
		var answer struct {
			Data struct {
				Result []struct {
					Metric map[string]string
					Value  [2]any
				}
			}
		}
		if err := json.Unmarshal(out, &answer); err != nil {
			t.Fatal(err)
		}
		for _, r := range answer.Data.Result {
			found, values = append(found, r.Metric), append(values, fmt.Sprint(r.Value[1]))
		}
		return found, values
	}
	wait := func(t *testing.T, what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(90 * time.Second); !ok(); time.Sleep(500 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("no " + what)
			}
		}
	}

	if out, err := exec.CommandContext(ctx, "docker", "exec", grafana, "curl", "-fsS", "localhost:3000/api/dashboards/uid/labctl").CombinedOutput(); err != nil || !strings.Contains(string(out), "__rate_interval") || strings.Contains(string(out), "$$") {
		t.Fatalf("dashboard: %v\n%.500s", err, out)
	}
	expected := map[string]int{"postgres": 1, "postgres-ha": 3, "scylla": 1, "scylla-cluster": 3, "redpanda": 3, "redis": 1, "redis-sentinel": 6, "redis-cluster": 6}
	for _, original := range catalog.All() {
		if original.Name == "grafana" {
			continue
		}
		t.Run(original.Name, func(t *testing.T) {
			s := services[original.Name]
			if s.Name != first.Name {
				start(t, s)
			}
			nodes := expected[original.Name]
			wait(t, fmt.Sprintf("numbers from %d nodes", nodes), func() bool {
				up := 0
				found, values := query(catalog.UpQuery)
				for i, labels := range found {
					if labels["service"] == original.Name && values[i] == "1" {
						up++
					}
				}
				return up == nodes
			})
			graphs := 0
			for _, row := range catalog.Dashboard() {
				if !slices.Contains(row.Services, original.Name) {
					continue
				}
				for _, p := range row.Panels {
					q := strings.ReplaceAll(p.Query, "$__rate_interval", "1m")
					wait(t, "data for "+p.Title, func() bool {
						found, _ := query(q)
						return slices.ContainsFunc(found, func(labels map[string]string) bool {
							return labels["service"] == original.Name || p.Legend != ""
						})
					})
					graphs++
				}
			}
			if graphs == 0 {
				t.Fatal("no graphs about it")
			}
			t.Logf("%d nodes, %d graphs", nodes, graphs)

			if err := b.Down(ctx, s); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.CommandContext(ctx, "docker", "network", "ls", "-q", "--filter", "name="+s.Project()+"_default").Output(); err != nil || len(out) > 0 {
				t.Errorf("its network is still there: %s %v", out, err)
			}
			wait(t, "end to its numbers", func() bool {
				found, _ := query(catalog.UpQuery)
				return !slices.ContainsFunc(found, func(labels map[string]string) bool { return labels["service"] == original.Name })
			})
		})
	}
}
