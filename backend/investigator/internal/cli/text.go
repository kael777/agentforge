package cli

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/audit"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/policy"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

func writeText(out io.Writer, r result) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s  %s", r.Target, r.Source, r.Status)
	if r.ObservedAt != nil {
		fmt.Fprintf(&b, "  %s", r.ObservedAt.Format(time.RFC3339))
	}
	fmt.Fprintln(&b)
	w := tabwriter.NewWriter(&b, 0, 0, 3, ' ', 0)
	switch v := r.Data.(type) {
	case ops.Overview:
		writeMetrics(w, v)
	case source.Topology:
		fmt.Fprintf(w, "revision %d  %s  gateways %s\n", v.Revision, v.Domain, strings.Join(v.Gateways, ", "))
		fmt.Fprintln(w, "SERVICE\tINSTANCE\tHOST\tENDPOINTS\tMIN READY")
		for _, svc := range v.Application.Services {
			for _, instance := range svc.Instances {
				var endpoints []string
				for _, ep := range instance.Endpoints {
					endpoints = append(endpoints, fmt.Sprintf("%s=%s:%d", ep.Name, ep.Protocol, ep.Port))
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\n", svc.ID, instance.ID, instance.Host, strings.Join(endpoints, ", "), svc.MinReady)
			}
		}
		fmt.Fprintln(w, "\nMATCH\tPATH\tDESTINATION")
		for _, route := range v.Routes {
			kind, path := "prefix", route.Prefix
			if route.Exact != "" {
				kind, path = "exact", route.Exact
			}
			dest := route.Service
			if route.Static != "" {
				dest = "static/" + route.Static
			}
			fmt.Fprintf(w, "%s\t%s\t%s\n", kind, path, dest)
		}
	case ops.Status:
		writeStatus(w, v)
	case preview:
		fmt.Fprintln(w, "DRY RUN  仅预演，未执行摘流")
		writeReport(w, v.Report)
		if v.ID != "" {
			fmt.Fprintf(w, "\n回放  af replay --id %s %s\n", v.ID, r.Target)
		}
	case []audit.Summary:
		if len(v) == 0 {
			fmt.Fprintln(w, "暂无本地记录。预演时加 --record 可保存报告。")
			break
		}
		fmt.Fprintln(w, "RECORDED (UTC)\tID\tTARGET\tDECISION\tREASON")
		for _, row := range v {
			fmt.Fprintf(w, "%s\t%s\t%s/%s\t%s\t%s\n", row.RecordedAt.UTC().Format(time.RFC3339), row.ID, row.ServiceID, row.TargetID, row.Final.Decision, row.Final.Reason)
		}
	case audit.ReplayResult:
		fmt.Fprintf(w, "%s  match=%t  original=%s\n", v.ID, v.Match, v.Original.Final.Decision)
		writeReport(w, v.Recomputed)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	_, err := io.WriteString(out, b.String())
	return err
}

func writeStatus(w io.Writer, s ops.Status) {
	fmt.Fprintf(w, "health %s  revision %d\n", s.Health, s.Revision)
	if g := s.Gateways; g != nil {
		consistent := "unknown"
		if g.RoutesConsistent != nil {
			consistent = fmt.Sprint(*g.RoutesConsistent)
		}
		fmt.Fprintf(w, "gateways %d/%d  routes_consistent=%s  %s\n", g.Observed, g.Expected, consistent, strings.Join(g.UnknownIDs, ", "))
	}
	names := slices.Sorted(maps.Keys(s.Services))
	summary, detail := false, false
	for _, id := range names {
		svc := s.Services[id]
		if svc.ReadinessSummary == nil {
			continue
		}
		if !summary {
			fmt.Fprintln(w, "SERVICE\tHEALTH\tREADY\tMIN\tNOT READY\tUNKNOWN")
			summary = true
		}
		fmt.Fprintf(w, "%s\t%s\t%d/%d\t%d\t%s\t%s\n", id, svc.Health, svc.Ready, svc.Expected, svc.MinReady, strings.Join(svc.NotReadyIDs, ","), strings.Join(svc.UnknownIDs, ","))
	}
	for _, id := range names {
		for _, row := range s.Services[id].Instances {
			if !detail {
				fmt.Fprintln(w, "\nSERVICE\tINSTANCE\tSTATE\tREASON")
				detail = true
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", id, row.InstanceID, row.Result.State, row.Result.Reason)
		}
	}
}

func writeReport(w io.Writer, r policy.EvaluationReport) {
	fmt.Fprintf(w, "%s/%s  %s  %s  %s\n", r.ServiceID, r.TargetID, r.Final.Decision, r.Final.Reason, r.EvaluatedAt.Format(time.RFC3339))
	fmt.Fprintln(w, "RULE\tSTATUS\tDECISION\tREASON")
	for _, rule := range r.Results {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", rule.Name, rule.Status, rule.Result.Decision, rule.Result.Reason)
	}
	if len(r.Final.Risks) != 0 {
		fmt.Fprintf(w, "risks  %s\n", strings.Join(r.Final.Risks, ", "))
	}
}
