package catalog

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Row is a part of the dashboard, about some of the services.
type Row struct {
	Title    string
	Services []string
	Panels   []Panel
}

// Panel is a graph. Its Query has one line per service and node, unless Legend
// says otherwise.
type Panel struct{ Title, Unit, Query, Legend string }

// UpQuery is 1 for each node that can be read and 0 for each that cannot. The
// exporters answer for a database that is down, so it looks at theirs too.
const UpQuery = `min by (service, node) ({__name__=~"up|redis_up|pg_up", job="labctl"})`

// Dashboard returns the rows of the built-in dashboard, after the one that shows
// which nodes are up.
func Dashboard() []Row {
	perNode := func(query string) string { return "sum by (service, node) (" + query + ")" }
	rate := func(counter string) string { return perNode("rate(" + counter + "[$__rate_interval])") }
	return []Row{
		{"Postgres", []string{"postgres", "postgres-ha"}, []Panel{
			{Title: "Transactions", Unit: "ops", Query: rate("pg_stat_database_xact_commit")},
			{Title: "Connections", Unit: "short", Query: perNode("pg_stat_activity_count")},
			{Title: "Rows written", Unit: "ops", Query: perNode("rate(pg_stat_database_tup_inserted[$__rate_interval]) + rate(pg_stat_database_tup_updated[$__rate_interval]) + rate(pg_stat_database_tup_deleted[$__rate_interval])")},
			{Title: "Rows read", Unit: "ops", Query: rate("pg_stat_database_tup_fetched")},
			{Title: "Database size", Unit: "bytes", Query: perNode(`pg_database_size_bytes{datname!~"template.*"}`)},
			{Title: "Replication lag", Unit: "s", Query: perNode("pg_replication_lag_seconds")},
		}},
		{"Redis", []string{"redis", "redis-sentinel", "redis-cluster"}, []Panel{
			{Title: "Commands", Unit: "ops", Query: rate("redis_commands_processed_total")},
			{Title: "Clients", Unit: "short", Query: perNode("redis_connected_clients")},
			{Title: "Memory", Unit: "bytes", Query: perNode("redis_memory_used_bytes")},
			{Title: "Keys", Unit: "short", Query: perNode("redis_db_keys")},
			{Title: "Keys found", Unit: "ops", Query: rate("redis_keyspace_hits_total")},
			{Title: "Keys not found", Unit: "ops", Query: rate("redis_keyspace_misses_total")},
		}},
		{"Redpanda", []string{"redpanda"}, []Panel{
			{Title: "Traffic", Unit: "Bps", Query: "sum by (redpanda_request) (rate(redpanda_kafka_request_bytes_total[$__rate_interval]))", Legend: "{{redpanda_request}}"},
			{Title: "Requests", Unit: "ops", Query: rate("redpanda_kafka_request_latency_seconds_count")},
			{Title: "Connections", Unit: "short", Query: perNode(`redpanda_rpc_active_connections{redpanda_server="kafka"}`)},
			{Title: "Memory", Unit: "bytes", Query: perNode("redpanda_memory_allocated_memory")},
			{Title: "Partitions", Unit: "short", Query: "max(redpanda_cluster_partitions)", Legend: "partitions"},
			{Title: "Unavailable partitions", Unit: "short", Query: "max(redpanda_cluster_unavailable_partitions)", Legend: "unavailable"},
		}},
		{"Scylla", []string{"scylla", "scylla-cluster"}, []Panel{
			{Title: "Requests", Unit: "ops", Query: rate("scylla_transport_requests_served")},
			{Title: "Connections", Unit: "short", Query: perNode("scylla_transport_current_connections")},
			{Title: "Load", Unit: "percent", Query: "max by (service, node) (scylla_reactor_utilization)"},
			{Title: "Memory", Unit: "bytes", Query: perNode("scylla_memory_allocated_memory")},
			{Title: "Data on disk", Unit: "bytes", Query: perNode("scylla_column_family_live_disk_space")},
			{Title: "Compactions waiting", Unit: "short", Query: perNode("scylla_compaction_manager_pending_compactions")},
		}},
	}
}

// grafanaCompose is the compose file with the dashboard filled in.
func grafanaCompose() []byte {
	type object = map[string]any
	var panels []object
	add := func(p Panel, kind string, x, y, w, h int, defaults, options object) {
		if p.Legend == "" {
			p.Legend = "{{service}} {{node}}"
		}
		defaults["unit"] = p.Unit
		panels = append(panels, object{
			"id": len(panels) + 1, "type": kind, "title": p.Title,
			"gridPos":     object{"x": x, "y": y, "w": w, "h": h},
			"datasource":  object{"type": "prometheus", "uid": "prometheus"},
			"targets":     []object{{"refId": "A", "expr": p.Query, "legendFormat": p.Legend}},
			"fieldConfig": object{"defaults": defaults, "overrides": []object{}},
			"options":     options,
		})
	}
	add(Panel{Title: "Nodes", Query: UpQuery}, "stat", 0, 0, 24, 5, object{
		"mappings": []object{{"type": "value", "options": object{
			"0": object{"text": "down", "color": "red"}, "1": object{"text": "up", "color": "green"}}}},
	}, object{"colorMode": "background", "graphMode": "none", "textMode": "value_and_name",
		"reduceOptions": object{"calcs": []string{"lastNotNull"}}})
	y := 5
	for _, row := range Dashboard() {
		panels = append(panels, object{"id": len(panels) + 1, "type": "row", "title": row.Title, "collapsed": false,
			"panels": []object{}, "gridPos": object{"x": 0, "y": y, "w": 24, "h": 1}})
		y++
		for i, p := range row.Panels {
			add(p, "timeseries", i%3*8, y+i/3*7, 8, 7, object{"min": 0}, object{
				"legend": object{"displayMode": "list", "placement": "bottom"}, "tooltip": object{"mode": "multi"}})
		}
		y += (len(row.Panels) + 2) / 3 * 7
	}
	dashboard, err := json.Marshal(object{
		"uid": "labctl", "title": "labctl", "schemaVersion": 39, "refresh": "10s",
		"time": object{"from": "now-15m", "to": "now"}, "panels": panels,
	})
	if err != nil {
		panic(err) // only plain values above
	}
	// YAML reads a JSON string as it is. Compose fills in variables, so $ needs
	// another one.
	text, err := json.Marshal(strings.ReplaceAll(string(dashboard), "$", "$$"))
	if err != nil {
		panic(err)
	}
	return bytes.Replace(grafana, []byte("DASHBOARD\n"), append(text, '\n'), 1)
}
