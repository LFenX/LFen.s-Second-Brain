package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"
)

type keywordField struct {
	Name string `json:"field_name"`
	Type int    `json:"type"`
}

// Feishu exports write the table identity and field definitions before the row arrays.
// Decode each row separately so even the largest table need not be materialized.
func searchKeywordTables(ctx context.Context, r io.Reader, document string, q keywordQuery) ([]keywordGroup, error) {
	return readSourceTables(ctx, r, document, q, nil)
}

type tableRowVisitor func(map[string]any)
type tableSchemaVisitor func(int, string, []string, bool) tableRowVisitor

func readSourceTables(ctx context.Context, r io.Reader, document string, q keywordQuery, visit tableSchemaVisitor) ([]keywordGroup, error) {
	d := json.NewDecoder(r)
	d.UseNumber()
	if err := keywordDelimiter(d, '['); err != nil {
		return nil, err
	}
	var groups []keywordGroup
	for d.More() {
		if err := keywordDelimiter(d, '{'); err != nil {
			return nil, err
		}
		var name string
		var fields []keywordField
		g := keywordGroup{offset: int64(q.page * keywordExampleLimit)}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return nil, err
			}
			switch key {
			case "name":
				err = d.Decode(&name)
			case "fields":
				err = d.Decode(&fields)
			case "records", "rows":
				if err = keywordDelimiter(d, '['); err != nil {
					break
				}
				scope := strings.ToLower(document + " " + name)
				var columns complaintMailColumns
				var visitRow tableRowVisitor
				var header []string
				if visit != nil && key == "records" {
					header = make([]string, len(fields))
					for j, f := range fields {
						header[j] = f.Name
					}
					visitRow = visit(len(groups), name, header, true)
				}
				if q.mailCount && key == "records" {
					names := make([]string, len(fields))
					for i, f := range fields {
						names[i] = f.Name
					}
					columns = complaintMailSchema(document, name, names)
					if columns.valid {
						g.mail = &complaintMailCount{}
					}
				}
				for i := 1; d.More(); i++ {
					if err = ctx.Err(); err != nil {
						return nil, err
					}
					if key == "records" {
						var row struct {
							ID     string         `json:"record_id"`
							Fields map[string]any `json:"fields"`
						}
						if err = d.Decode(&row); err != nil {
							return nil, err
						}
						if q.mailCount {
							if g.mail != nil {
								g.mail.record(q, scope, row.Fields["邮件编号"], row.Fields[columns.dateName], row.Fields)
							}
							continue
						}
						if visit != nil {
							if visitRow != nil {
								visitRow(row.Fields)
							}
							continue
						}
						matchKeywordRecord(&g, q, scope, fields, row.Fields, row.ID)
					} else {
						var cells []any
						if err = d.Decode(&cells); err != nil {
							return nil, err
						}
						if q.mailCount {
							if i == 1 {
								names := make([]string, len(cells))
								for j, c := range cells {
									names[j] = keywordCellText(c)
								}
								columns = complaintMailSchema(document, name, names)
								if columns.valid {
									g.mail = &complaintMailCount{}
								}
							} else if g.mail != nil && columns.date < len(cells) {
								var id any
								if columns.id < len(cells) {
									id = cells[columns.id]
								}
								g.mail.record(q, scope, id, cells[columns.date], cells)
							}
							continue
						}
						if visit != nil {
							if i == 1 {
								header = make([]string, len(cells))
								for j, v := range cells {
									header[j], _ = v.(string)
								}
								visitRow = visit(len(groups), name, header, false)
							} else if visitRow != nil {
								row := make(map[string]any, len(cells))
								for j, v := range cells {
									if j < len(header) && header[j] != "" {
										row[header[j]] = v
									}
								}
								visitRow(row)
							}
							continue
						}
						text := keywordCellText(cells)
						lower := strings.ToLower(text)
						if text != "" && (q.date == "" || strings.Contains(text, q.date)) && q.matches(scope, lower) {
							g.hit(fmt.Sprintf("第 %d 行 · %s", i, text))
						}
					}
				}
				err = keywordDelimiter(d, ']')
			default:
				var skip json.RawMessage
				err = d.Decode(&skip)
			}
			if err != nil {
				return nil, err
			}
		}
		if err := keywordDelimiter(d, '}'); err != nil {
			return nil, err
		}
		g.source = document + " / " + name
		groups = append(groups, g)
	}
	if err := keywordDelimiter(d, ']'); err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, fmt.Errorf("invalid trailing table data")
	}
	return groups, nil
}

func keywordDelimiter(d *json.Decoder, want json.Delim) error {
	t, err := d.Token()
	if err != nil {
		return err
	}
	if t != want {
		return fmt.Errorf("invalid table structure")
	}
	return nil
}

func keywordCellText(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	case []any:
		var parts []string
		for _, val := range v {
			if text := keywordCellText(val); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, " ")
	case map[string]any:
		for _, k := range []string{"text", "name", "value"} {
			if val, ok := v[k]; ok {
				return keywordCellText(val)
			}
		}
		var keys []string
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var parts []string
		for _, k := range keys {
			parts = append(parts, keywordCellText(v[k]))
		}
		return strings.Join(parts, " ")
	}
	return ""
}

func keywordRecordDate(value any) string {
	if n, ok := value.(json.Number); ok {
		if ms, err := n.Int64(); err == nil {
			return time.UnixMilli(ms).In(keywordZone).Format(time.DateOnly)
		}
	}
	text := keywordCellText(value)
	if len(text) >= 10 {
		return text[:10]
	}
	return text
}

func matchKeywordRecord(g *keywordGroup, q keywordQuery, scope string, fields []keywordField, values map[string]any, id string) {
	if q.date != "" {
		found := false
		if v, ok := values["日期"]; ok {
			found = keywordRecordDate(v) == q.date
		} else {
			for _, f := range fields {
				if (f.Type == 5 || strings.Contains(f.Name, "时间") || strings.Contains(f.Name, "日期")) && keywordRecordDate(values[f.Name]) == q.date {
					found = true
					break
				}
			}
		}
		if !found {
			return
		}
	}
	var all strings.Builder
	for _, f := range fields {
		if value, ok := values[f.Name]; ok {
			all.WriteString(f.Name)
			all.WriteByte(' ')
			all.WriteString(keywordCellText(value))
			all.WriteByte('\n')
		}
	}
	if !q.matches(scope, strings.ToLower(id+" "+all.String())) {
		return
	}
	if q.summary {
		if category := keywordCellText(values["一级分类"]); category != "" && values["邮件编号"] != nil {
			if g.categories == nil {
				g.categories = map[string]int{}
			}
			g.categories[category]++
		}
	}
	if g.count < g.offset || len(g.examples) >= keywordExampleLimit {
		g.count++
		return
	}
	var summary []string
	for _, key := range []string{"邮件编号", "一级分类", "二级分类", "主题和摘要", "标题", "总结", "主题原文"} {
		if text := keywordCellText(values[key]); text != "" {
			summary = append(summary, text)
		}
	}
	if len(summary) == 0 {
		for _, f := range fields {
			if text := keywordCellText(values[f.Name]); text != "" {
				summary = append(summary, f.Name+" "+text)
				if len(summary) >= 4 {
					break
				}
			}
		}
	}
	if len(summary) == 0 {
		summary = append(summary, id)
	}
	g.hit(strings.Join(summary, " · "))
}
