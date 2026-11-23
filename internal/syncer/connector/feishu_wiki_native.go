package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func (f feishuWikiFile) filename() string {
	name := firstNonEmpty(f.title, f.nodeToken)
	switch f.objType {
	case "docx":
		return name + ".txt"
	case "sheet", "bitable":
		return name + ".json"
	default:
		return name
	}
}

// nativeData reads a Feishu business envelope without converting numeric cells to floats.
func (c *FeishuWikiConnector) nativeData(ctx context.Context, endpoint string, target any) error {
	token, err := c.getAccessToken(ctx)
	if err != nil {
		return err
	}
	resp, err := c.feishuDoRequest(ctx, http.MethodGet, c.baseURL+"/open-apis/"+endpoint, nil, map[string]string{"Authorization": "Bearer " + token})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	limit := c.maxFileSizeBytes + 1024*1024
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(b)) > limit {
		return fmt.Errorf("Feishu response exceeds size limit")
	}
	var envelope struct {
		Code *int
		Data json.RawMessage
	}
	if err := json.Unmarshal(b, &envelope); err != nil {
		return fmt.Errorf("Feishu returned invalid JSON (HTTP %d)", resp.StatusCode)
	}
	if envelope.Code == nil || *envelope.Code != 0 || resp.StatusCode != 200 {
		code := -1
		if envelope.Code != nil {
			code = *envelope.Code
		}
		return fmt.Errorf("Feishu native content HTTP %d, code %d", resp.StatusCode, code)
	}
	if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return fmt.Errorf("Feishu omitted native data")
	}
	return json.Unmarshal(envelope.Data, target)
}

func (c *FeishuWikiConnector) readNative(ctx context.Context, f feishuWikiFile) ([]byte, error) {
	id := url.PathEscape(f.objToken)
	switch f.objType {
	case "docx":
		var data struct{ Content *string }
		if err := c.nativeData(ctx, "docx/v1/documents/"+id+"/raw_content", &data); err != nil {
			return nil, err
		}
		if data.Content == nil {
			return nil, fmt.Errorf("Feishu omitted document text")
		}
		if int64(len(*data.Content)) > c.maxFileSizeBytes {
			return nil, fmt.Errorf("Feishu document exceeds size limit")
		}
		return []byte(*data.Content), nil
	case "sheet":
		return c.readSheets(ctx, id)
	case "bitable":
		return c.readBase(ctx, id)
	default:
		return nil, fmt.Errorf("unsupported Feishu native object %q", f.objType)
	}
}

type nativeTable struct {
	Name    string              `json:"name"`
	ID      string              `json:"id"`
	Fields  []json.RawMessage   `json:"fields,omitempty"`
	Records []json.RawMessage   `json:"records,omitempty"`
	Rows    [][]json.RawMessage `json:"rows,omitempty"`
}

// Object key order in Feishu responses can change between identical reads.
func stableNativeValue(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 || (raw[0] != '{' && raw[0] != '[') {
		return raw, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func encodeTables(tables []nativeTable, limit int64) ([]byte, error) {
	b, err := json.Marshal(tables)
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("Feishu tables exceed size limit")
	}
	return b, nil
}

func sheetColumn(n int) string {
	s := ""
	for n > 0 {
		n--
		s = string(rune('A'+n%26)) + s
		n /= 26
	}
	return s
}

func (c *FeishuWikiConnector) readSheets(ctx context.Context, id string) ([]byte, error) {
	var meta struct {
		Sheets []struct {
			ID    string `json:"sheet_id"`
			Title string
			Kind  string `json:"resource_type"`
			Grid  struct {
				Rows int `json:"row_count"`
				Cols int `json:"column_count"`
			} `json:"grid_properties"`
		}
	}
	if err := c.nativeData(ctx, "sheets/v3/spreadsheets/"+id+"/sheets/query", &meta); err != nil {
		return nil, err
	}
	if meta.Sheets == nil {
		return nil, fmt.Errorf("Feishu omitted worksheet list")
	}
	tables := make([]nativeTable, 0, len(meta.Sheets))
	var size int64
	for _, sh := range meta.Sheets {
		if sh.Kind != "" && sh.Kind != "sheet" {
			return nil, fmt.Errorf("unsupported worksheet type %q", sh.Kind)
		}
		t := nativeTable{ID: sh.ID, Name: sh.Title}
		if sh.Grid.Rows < 0 || sh.Grid.Cols < 0 || int64(sh.Grid.Rows) > c.maxFileSizeBytes || int64(sh.Grid.Cols) > c.maxFileSizeBytes {
			return nil, fmt.Errorf("invalid worksheet dimensions")
		}
		for first := 1; first <= sh.Grid.Rows && sh.Grid.Cols > 0; first += 250 {
			last := min(first+249, sh.Grid.Rows)
			rows := make([][]json.RawMessage, last-first+1)
			for col := 1; col <= sh.Grid.Cols; col += 80 {
				right := min(col+79, sh.Grid.Cols)
				address := sh.ID + "!" + sheetColumn(col) + strconv.Itoa(first) + ":" + sheetColumn(right) + strconv.Itoa(last)
				var data struct {
					ValueRange *struct{ Values [][]json.RawMessage } `json:"valueRange"`
				}
				if err := c.nativeData(ctx, "sheets/v2/spreadsheets/"+id+"/values/"+url.PathEscape(address), &data); err != nil {
					return nil, err
				}
				if data.ValueRange == nil || len(data.ValueRange.Values) > len(rows) {
					return nil, fmt.Errorf("invalid worksheet range")
				}
				for i, values := range data.ValueRange.Values {
					if len(values) > right-col+1 {
						return nil, fmt.Errorf("invalid worksheet columns")
					}
					// Preserve coordinates across chunks but omit trailing empty cells.
					for len(values) > 0 && bytes.Equal(values[len(values)-1], []byte("null")) {
						values = values[:len(values)-1]
					}
					if len(values) == 0 {
						continue
					}
					for len(rows[i]) < col-1 {
						rows[i] = append(rows[i], nil)
						size += 5
					}
					for j, v := range values {
						data, err := stableNativeValue(v)
						if err != nil {
							return nil, err
						}
						values[j] = data
						size += int64(len(data) + 1)
					}
					if size > c.maxFileSizeBytes {
						return nil, fmt.Errorf("Feishu workbook exceeds size limit")
					}
					rows[i] = append(rows[i], values...)
				}
			}
			t.Rows = append(t.Rows, rows...)
		}
		for len(t.Rows) > 0 && len(t.Rows[len(t.Rows)-1]) == 0 {
			t.Rows = t.Rows[:len(t.Rows)-1]
		}
		tables = append(tables, t)
	}
	return encodeTables(tables, c.maxFileSizeBytes)
}

func (c *FeishuWikiConnector) baseItems(ctx context.Context, endpoint string, budget *int64) ([]json.RawMessage, error) {
	items := []json.RawMessage{}
	cursor := ""
	seen := map[string]bool{}
	for {
		var page struct {
			Items []json.RawMessage
			More  bool   `json:"has_more"`
			Next  string `json:"page_token"`
		}
		q := url.Values{"page_size": {"100"}}
		if cursor != "" {
			q.Set("page_token", cursor)
		}
		if err := c.nativeData(ctx, endpoint+"?"+q.Encode(), &page); err != nil {
			return nil, err
		}
		if page.Items == nil && page.More {
			return nil, fmt.Errorf("Feishu omitted Base items")
		}
		for i, v := range page.Items {
			data, err := stableNativeValue(v)
			if err != nil {
				return nil, err
			}
			page.Items[i] = data
			*budget -= int64(len(data) + 1)
			if *budget < 0 {
				return nil, fmt.Errorf("Feishu Base exceeds size limit")
			}
		}
		items = append(items, page.Items...)
		if !page.More {
			return items, nil
		}
		if page.Next == "" || seen[page.Next] {
			return nil, fmt.Errorf("invalid Feishu Base pagination")
		}
		cursor = page.Next
		seen[cursor] = true
	}
}

func (c *FeishuWikiConnector) readBase(ctx context.Context, id string) ([]byte, error) {
	base := "bitable/v1/apps/" + id + "/tables"
	budget := c.maxFileSizeBytes
	list, err := c.baseItems(ctx, base, &budget)
	if err != nil {
		return nil, err
	}
	tables := make([]nativeTable, 0, len(list))
	for _, raw := range list {
		var info struct {
			ID   string `json:"table_id"`
			Name string
		}
		if err := json.Unmarshal(raw, &info); err != nil {
			return nil, err
		}
		if strings.TrimSpace(info.ID) == "" {
			return nil, fmt.Errorf("Feishu omitted table identity")
		}
		prefix := base + "/" + url.PathEscape(info.ID)
		fields, err := c.baseItems(ctx, prefix+"/fields", &budget)
		if err != nil {
			return nil, err
		}
		records, err := c.baseItems(ctx, prefix+"/records", &budget)
		if err != nil {
			return nil, err
		}
		tables = append(tables, nativeTable{ID: info.ID, Name: info.Name, Fields: fields, Records: records})
	}
	return encodeTables(tables, c.maxFileSizeBytes)
}
