package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"ragflow/internal/dao"
	"ragflow/internal/entity"
	"ragflow/internal/permission"
)

type cachedTableSchema struct {
	version string
	tables  []queryTable
}
type tableSchemaCache struct {
	mu   sync.Mutex
	docs map[string]cachedTableSchema
}

func (s *ChatPipelineService) tableCatalog(ctx context.Context, docs []entity.Document) ([]queryTable, error) {
	var all []queryTable
	blocked := map[string]bool{}
	for i := range docs {
		d := &docs[i]
		if !strings.EqualFold(strings.TrimPrefix(d.Suffix, "."), "json") || isAIAccountRegister(*d.Name) {
			continue
		}
		// Schema labels are model input too. Protected domains stay local, even when an identical schema is already cached.
		if _, checked := blocked[d.KbID]; !checked {
			e := permission.CheckDatasetModelUse(ctx, dao.DB, []string{d.KbID}, "generation")
			if e != nil && !errors.Is(e, permission.ErrKnowledgeModelUseDenied) {
				return nil, e
			}
			blocked[d.KbID] = e != nil
		}
		if blocked[d.KbID] {
			continue
		}
		source, err := s.MetadataSvc.DocumentSourceOnly(ctx, d)
		if err != nil {
			return nil, err
		}
		if !source {
			continue
		}
		var version string
		if d.ContentHash != nil {
			version = *d.ContentHash
		}
		if d.UpdateTime != nil {
			version += ":" + strconv.FormatInt(*d.UpdateTime, 10)
		}
		cache := &s.tableSchemas
		cache.mu.Lock()
		entry, ok := cache.docs[d.ID]
		cache.mu.Unlock()
		tables := entry.tables
		if !ok || version == "" || entry.version != version {
			tables = nil
			err = visitDocumentTables(ctx, d, func(i int, name string, fields []string, declared bool) tableRowVisitor {
				if !validColumnNames(fields) {
					return nil
				}
				tables = append(tables, queryTable{Declared: declared, Document: d.ID, Index: i, Name: name, Fields: fields})
				return nil
			})
			if err != nil {
				return nil, err
			}
			if version != "" {
				cache.mu.Lock()
				if cache.docs == nil || len(cache.docs) >= 128 {
					cache.docs = map[string]cachedTableSchema{}
				}
				cache.docs[d.ID] = cachedTableSchema{version: version, tables: tables}
				cache.mu.Unlock()
			}
		}
		for _, t := range tables {
			t.ID = fmt.Sprintf("T%d", len(all)+1)
			t.Source = *d.Name + " / " + t.Name
			all = append(all, t)
		}
	}
	return all, nil
}

func validColumnNames(fields []string) bool {
	if len(fields) == 0 || len(fields) > 256 {
		return false
	}
	seen := map[string]bool{}
	for _, f := range fields {
		if f == "" || utf8.RuneCountInString(f) > 64 || seen[f] || strings.IndexFunc(f, unicode.IsControl) >= 0 {
			return false
		}
		seen[f] = true
	}
	return true
}

func visitDocumentTables(ctx context.Context, d *entity.Document, visit tableSchemaVisitor) error {
	r, err := openKeywordOriginal(ctx, d)
	if err != nil {
		return err
	}
	defer r.Close()
	_, err = readSourceTables(ctx, r, *d.Name, keywordQuery{}, visit)
	return err
}

func executeTableQuery(ctx context.Context, p tableQueryPlan, tables []queryTable, docs []entity.Document) (string, error) {
	if err := p.validate(tables); err != nil {
		return "", err
	}
	type selection struct {
		table queryTable
		spec  tableSelection
	}
	selected := map[string]map[int]selection{}
	for _, spec := range p.Sources {
		for _, t := range tables {
			if t.ID == spec.Table {
				if selected[t.Document] == nil {
					selected[t.Document] = map[int]selection{}
				}
				selected[t.Document][t.Index] = selection{t, spec}
				break
			}
		}
	}
	var result tableQueryResult
	for i := range docs {
		d := &docs[i]
		work := selected[d.ID]
		if len(work) == 0 {
			continue
		}
		seen := 0
		err := visitDocumentTables(ctx, d, func(i int, name string, fields []string, declared bool) tableRowVisitor {
			hit, ok := work[i]
			if !ok || name != hit.table.Name || !slices.Equal(fields, hit.table.Fields) {
				return nil
			}
			seen++
			return func(row map[string]any) { result.add(p, hit.spec, hit.table.Source, row) }
		})
		if err != nil {
			return "", err
		}
		if seen != len(work) {
			return "", fmt.Errorf("查询期间表结构已更新，请重新提问")
		}
	}
	return result.answer(p, tables), nil
}
