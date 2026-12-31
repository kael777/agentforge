// Command rageval runs L4.6/7 retrieval comparisons on synthetic incidents.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/kael777/agentforge/backend/investigator/internal/memory"
)

func main() {
	if err := run(context.Background(), os.Stdout, os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, w io.Writer, args []string) error {
	flags := flag.NewFlagSet("rageval", flag.ContinueOnError)
	asJSON := flags.Bool("json", false, "输出机器可读的完整结果")
	graph := flags.Bool("graph", false, "对比精确前十名和不同 HNSW 搜索宽度")
	pg := flags.Bool("pg", false, "在本机 L4.7 实验库增加 pgvector 对照")
	chroma := flags.String("chroma", "", "运行 Chroma 对照的 Python 解释器路径")
	challenge := flags.Bool("challenge", false, "改用未参与调参的第二组问题")
	query := flags.String("query", "", "展开评测集中某个问题的排名与分数")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *query != "" && (*graph || *asJSON) || *graph && (*challenge || *pg || *chroma != "") {
		return errors.New("用法 rageval [-challenge] [-pg] [-chroma python] [-json | -query 评测问题] 或 rageval -graph [-json]")
	}
	if *graph {
		r, err := compareGraph(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			return json.NewEncoder(w).Encode(r)
		}
		fmt.Fprintf(w, "%d × %d 维，%d 个查询，M=%d，efConstruction=%d，建图 %.1f ms\n", r.Documents, r.Dimensions, r.Queries, r.M, r.EFConstruction, r.BuildMS)
		fmt.Fprintf(w, "耗时取 %d 批的每次查询均值中位数\n", r.Rounds)
		fmt.Fprintf(w, "efSearch   Recall@%d   平均比较次数   每次耗时 μs\n", r.K)
		fmt.Fprintf(w, "exact         1.000        %6d        %7.1f\n", r.Documents, r.ExactMeanUS)
		for _, s := range r.Searches {
			fmt.Fprintf(w, "%-8d      %.3f        %6.1f        %7.1f\n", s.EF, s.Recall, s.Comparisons, s.MeanUS)
		}
		return nil
	}
	repeats := 256
	var stores []backend
	if *pg {
		stores = append(stores, postgresBackend("lessons/pgvector/lab.password"))
	}
	if *chroma != "" {
		stores = append(stores, chromaBackend(*chroma))
	}
	if len(stores) > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, storeTimeout)
		defer cancel()
		// 跨进程实验对照有序 ID，避免把管道、网络往返和内存检索混为一个性能指标。
		repeats = 1
	}
	if *query != "" {
		repeats = 1
	}
	r, err := evaluate(ctx, repeats, *challenge, stores...)
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(w).Encode(r)
	}
	if *query != "" {
		found := false
		for _, m := range r.Methods {
			for _, row := range m.Rows {
				if row.Query != *query {
					continue
				}
				if !found {
					fmt.Fprintf(w, "%s · 标注 %v\n", row.Query, row.Want)
					found = true
				}
				fmt.Fprintln(w, m.Mode)
				if len(row.Found) == 0 {
					fmt.Fprintln(w, "  无命中")
				}
				for i, id := range row.Found {
					s := row.Matches[i]
					fmt.Fprintf(w, "  %d %-15s BM25 %.3f  cos %.3f  RRF %.5f  final %.3f\n", i+1, id, s.BM25, s.Cosine, s.RRF, s.Final)
				}
			}
		}
		if !found {
			return errors.New("请传入所选问题集中的完整问题")
		}
		return nil
	}
	s := r.Methods[0].Stats
	fmt.Fprintf(w, "%d 篇模拟资料 · %d 个有答案问题 · %d 个无答案问题 · K=%d", r.Documents, s.Positives, s.Negatives, r.K)
	column := "与 Go 同序"
	if len(stores) == 0 {
		fmt.Fprintf(w, " · 每题计时 %d 次", r.Repeats)
		column = "平均 μs"
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "method         Recall@3   P@3   MRR@3   Top1  正确留空  相关占比 ", column)
	for _, m := range r.Methods {
		s := m.Stats
		value := "-"
		if len(stores) == 0 {
			value = fmt.Sprintf("%5.1f", m.MeanUS)
		} else if m.Reference != "" {
			value = fmt.Sprintf("%d/%d (%s)", m.SameRanking, len(m.Rows), m.Reference)
		}
		fmt.Fprintf(w, "%-14s  %.3f   %.3f  %.3f   %.3f   %.3f     %.3f    %s\n", m.Mode, s.Recall, s.Precision, s.MRR, s.Top1, s.Abstain, s.HitPrecision, value)
	}
	for _, m := range r.Methods {
		if m.Mode != memory.Rerank {
			continue
		}
		for _, row := range m.Rows {
			if len(row.Want) == 0 && len(row.Found) > 0 {
				fmt.Fprintf(w, "重排误召回 · %s → %s\n", row.Query, strings.Join(row.Found, ", "))
			} else if len(row.Want) > 0 && (len(row.Found) == 0 || !slices.Contains(row.Want, row.Found[0])) {
				fmt.Fprintf(w, "重排首位未命中 · %s → %v，预期 %v\n", row.Query, row.Found, row.Want)
			}
		}
	}
	return nil
}
