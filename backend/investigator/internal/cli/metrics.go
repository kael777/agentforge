package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

func (a App) metrics(ctx context.Context, o options, r result) (result, int) {
	reader := source.Metrics{Sites: a.Reader}
	bound, err := reader.Bind(ctx, o.target, o.window)
	if err != nil {
		return r.queryError(ctx, err)
	}
	data, err := reader.Overview(ctx, bound)
	if err != nil {
		return r.queryError(ctx, err)
	}
	r.ObservedAt = &bound.EndUTC
	r.Data = data
	return r, 0
}

func writeMetrics(w io.Writer, v ops.Overview) {
	fmt.Fprintf(w, "service %s  window %s  revision %d\n", v.Scope.Service, v.Scope.EndUTC.Sub(v.Scope.StartUTC), v.Scope.Revision)
	fmt.Fprintln(w, "LAYER\tREQUESTS\t5XX")
	fmt.Fprintf(w, "api\t%d\t%d\ngateways\t%d\t%d\n", v.API.Requests, v.API.Errors5xx, v.Gateways.Requests, v.Gateways.Errors5xx)
	fmt.Fprintln(w, "同一批流量的不同观测位置，不能跨层相加。")
}
