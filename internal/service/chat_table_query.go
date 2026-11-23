package service

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// A table plan refers only to fields from the authorized source catalog.
// The executor supports fixed read-only operations; it never evaluates model-generated code.
type tableQueryPlan struct {
	unit      string
	Operation string           `json:"operation"`
	From      string           `json:"from,omitempty"`
	To        string           `json:"to,omitempty"`
	Limit     int              `json:"limit,omitempty"`
	Order     string           `json:"order,omitempty"`
	Sources   []tableSelection `json:"sources,omitempty"`
}

type tableSelection struct {
	Table   string           `json:"table"`
	Key     string           `json:"key,omitempty"`
	Date    string           `json:"date,omitempty"`
	Group   string           `json:"group,omitempty"`
	Value   string           `json:"value,omitempty"`
	Filters []tableCondition `json:"filters,omitempty"`
}
type tableCondition struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value string `json:"value"`
}
type queryTable struct {
	Declared bool
	Index    int
	ID       string
	Source   string
	Document string
	Name     string
	Fields   []string
}

func (p tableQueryPlan) validate(tables []queryTable) error {
	if p.Operation != "count" && p.Operation != "sum" && p.Operation != "average" {
		return fmt.Errorf("统计操作不受支持")
	}
	if len(p.Sources) == 0 || len(p.Sources) > len(tables) {
		return fmt.Errorf("需要指定可查询的表")
	}
	for _, d := range []string{p.From, p.To} {
		if d != "" {
			if _, e := time.Parse(time.DateOnly, d); e != nil {
				return fmt.Errorf("无效的日期范围")
			}
		}
	}
	if p.From != "" && p.To != "" && p.From > p.To {
		return fmt.Errorf("日期范围顺序有误")
	}
	if p.Limit < 0 || p.Limit > 100 || (p.Order != "" && p.Order != "asc" && p.Order != "desc") || ((p.Limit > 0 || p.Order != "") && p.Sources[0].Group == "") {
		return fmt.Errorf("无效的分组排序或条数")
	}
	seen := map[string]bool{}
	for _, sel := range p.Sources {
		var table *queryTable
		for i := range tables {
			if tables[i].ID == sel.Table {
				table = &tables[i]
				break
			}
		}
		if table == nil || seen[sel.Table] {
			return fmt.Errorf("选择的表无效或重复")
		}
		seen[sel.Table] = true
		if sel.Key == "" && len(p.Sources) > 1 {
			return fmt.Errorf("跨表统计需要可核对的去重字段")
		}
		if (p.From != "" || p.To != "") && sel.Date == "" {
			return fmt.Errorf("按日期统计需要日期字段")
		}
		if (p.Operation == "count") != (sel.Value == "") {
			return fmt.Errorf("度量字段与统计操作不符")
		}
		if (p.Sources[0].Group == "") != (sel.Group == "") {
			return fmt.Errorf("跨表分组字段不一致")
		}
		names := map[string]bool{}
		for _, name := range table.Fields {
			names[name] = true
		}
		fields := []string{sel.Key, sel.Date, sel.Group, sel.Value}
		for _, f := range sel.Filters {
			if f.Field == "" || f.Value == "" || (f.Op != "eq" && f.Op != "contains") {
				return fmt.Errorf("无效的筛选条件")
			}
			fields = append(fields, f.Field)
		}
		for _, f := range fields {
			if f != "" && !names[f] {
				return fmt.Errorf("字段不在所选表中")
			}
		}
	}
	return nil
}

type queryMetric struct {
	count int
	sum   float64
}
type queryEntry struct {
	group string
	value float64
}
type tableQueryResult struct {
	Keys                map[string]queryEntry
	Groups              map[string]queryMetric
	Sources             map[string]bool
	Undated             map[string]bool
	Missing, Conflicted int
	Covered             bool
	Latest              string
}

func (r *tableQueryResult) add(p tableQueryPlan, s tableSelection, source string, row map[string]any) {
	if r.Groups == nil {
		r.Groups = map[string]queryMetric{}
		r.Keys = map[string]queryEntry{}
		r.Sources = map[string]bool{}
		r.Undated = map[string]bool{}
	}
	r.Sources[source] = true
	if p.From != "" || p.To != "" {
		day := keywordRecordDate(row[s.Date])
		if _, err := time.Parse(time.DateOnly, day); err != nil {
			r.Undated[source] = true
			return
		}
		if day > r.Latest {
			r.Latest = day
		}
		if (p.From != "" && day < p.From) || (p.To != "" && day > p.To) {
			return
		}
	}
	r.Covered = true
	for _, f := range s.Filters {
		got := strings.ToLower(strings.TrimSpace(keywordCellText(row[f.Field])))
		want := strings.ToLower(strings.TrimSpace(f.Value))
		if (f.Op == "eq" && got != want) || (f.Op == "contains" && !strings.Contains(got, want)) {
			return
		}
	}
	e := queryEntry{}
	if s.Group != "" {
		e.group = strings.TrimSpace(keywordCellText(row[s.Group]))
		if e.group == "" {
			e.group = "（未填写）"
		}
	}
	if s.Value != "" {
		n, err := strconv.ParseFloat(strings.TrimSpace(keywordCellText(row[s.Value])), 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			r.Missing++
			return
		}
		e.value = n
	}
	if s.Key != "" {
		id := strings.TrimSpace(keywordCellText(row[s.Key]))
		if id == "" {
			r.Missing++
			return
		}
		if old, ok := r.Keys[id]; ok {
			if old != e {
				r.Conflicted++
			}
			return
		}
		r.Keys[id] = e
	}
	metric := r.Groups[e.group]
	metric.count++
	metric.sum += e.value
	r.Groups[e.group] = metric
}

func tablePeriod(from, to string) string {
	switch {
	case from == to:
		return from
	case from == "":
		return "截至 " + to
	case to == "":
		return from + " 起"
	default:
		return from + " 至 " + to
	}
}
func (m queryMetric) value(op string) float64 {
	switch op {
	case "count":
		return float64(m.count)
	case "average":
		if m.count == 0 {
			return 0
		}
		return m.sum / float64(m.count)
	default:
		return m.sum
	}
}
func queryMetricText(op string, m queryMetric) string {
	switch op {
	case "count":
		return strconv.Itoa(m.count)
	case "average":
		if m.count == 0 {
			return "无可用数值"
		}
		return strconv.FormatFloat(m.sum/float64(m.count), 'f', -1, 64)
	default:
		return strconv.FormatFloat(m.sum, 'f', -1, 64)
	}
}
func (r *tableQueryResult) answer(p tableQueryPlan, tables []queryTable) string {
	var b strings.Builder
	sources := make([]string, 0, len(p.Sources))
	for _, s := range p.Sources {
		for _, t := range tables {
			if t.ID == s.Table {
				sources = append(sources, keywordExcerpt(t.Source))
				break
			}
		}
	}
	if d := tablePeriod(p.From, p.To); d != "" {
		fmt.Fprintf(&b, "%s（北京时间）\n\n", d)
	}
	var predicates []string
	seenPredicates := map[string]bool{}
	for _, source := range p.Sources {
		for _, f := range source.Filters {
			op := "等于"
			if f.Op == "contains" {
				op = "包含"
			}
			label := keywordExcerpt(f.Field) + op + "「" + keywordExcerpt(f.Value) + "」"
			if !seenPredicates[label] {
				seenPredicates[label] = true
				predicates = append(predicates, label)
			}
		}
	}
	if len(predicates) > 0 {
		fmt.Fprintf(&b, "筛选条件：%s。\n\n", strings.Join(predicates, "、"))
	}
	key := p.Sources[0].Key
	var total queryMetric
	for _, g := range r.Groups {
		total.count += g.count
		total.sum += g.sum
	}
	switch {
	case r.Missing > 0 && total.count == 0:
		b.WriteString("匹配记录缺少有效编号或数值，无法得出可靠结果。")
	case r.Conflicted > 0:
		b.WriteString("同一编号在所选表中的分组或数值不一致，无法给出可靠统计。")
	case !r.Covered && (p.From != "" || p.To != ""):
		b.WriteString("所选表没有可核对的当期记录，无法确定实际数量。")
		if r.Latest != "" {
			fmt.Fprintf(&b, "已收录的最新日期为 %s。", r.Latest)
		}
	default:
		label := map[string]string{"count": "记录数", "sum": "合计", "average": "平均值"}[p.Operation]
		if p.Operation != "count" {
			label = keywordExcerpt(p.Sources[0].Value) + label
		}
		if p.Operation == "count" && key != "" {
			label = keywordExcerpt(key) + "去重数"
		}
		metricText := queryMetricText(p.Operation, total)
		if p.unit != "" {
			metricText += " " + p.unit
		}
		if p.Operation == "count" && key != "" {
			fmt.Fprintf(&b, "按「%s」去重，共 **%s**。", keywordExcerpt(key), metricText)
		} else {
			fmt.Fprintf(&b, "%s：**%s**。", label, metricText)
		}
		if key != "" && p.Operation != "count" {
			fmt.Fprintf(&b, "按「%s」去重。", keywordExcerpt(key))
		}
		if group := p.Sources[0].Group; group != "" && len(r.Groups) > 0 {
			fmt.Fprintf(&b, "\n\n按「%s」分组：", keywordExcerpt(group))
			labels := make([]string, 0, len(r.Groups))
			for k := range r.Groups {
				labels = append(labels, k)
			}
			sort.Slice(labels, func(i, j int) bool {
				a, c := r.Groups[labels[i]], r.Groups[labels[j]]
				av, bv := a.value(p.Operation), c.value(p.Operation)
				if av != bv {
					if p.Order == "asc" {
						return av < bv
					}
					return av > bv
				}
				return labels[i] < labels[j]
			})
			limit := p.Limit
			if limit == 0 {
				limit = 30
			}
			for i, k := range labels {
				if i == limit {
					fmt.Fprintf(&b, "\n另有 %d 组。", len(labels)-i)
					break
				}
				fmt.Fprintf(&b, "\n- %s：%s", keywordExcerpt(k), queryMetricText(p.Operation, r.Groups[k]))
			}
		}
	}
	if len(r.Undated) > 0 {
		var names []string
		for k := range r.Undated {
			names = append(names, keywordExcerpt(k))
		}
		sort.Strings(names)
		fmt.Fprintf(&b, "\n\n%s 有记录缺少有效日期，未计入该时段。", strings.Join(names, "；"))
	}
	if r.Missing > 0 && total.count > 0 {
		b.WriteString("\n\n部分匹配记录缺少有效编号或数值，未计入。")
	}
	fmt.Fprintf(&b, "\n\n本地来源：%s", strings.Join(sources, "；"))
	return b.String()
}
