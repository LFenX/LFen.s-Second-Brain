package service

import (
	"encoding/json"
	"strings"
	"testing"

	"ragflow/internal/entity"
	"ragflow/internal/permission"
)

func TestTablePlannerEnvelopeExcludesRowsHistoryAndSourceNames(t *testing.T) {
	tables := []queryTable{{ID: "T1", Declared: true, Name: "private-doc", Source: "secret-filename", Fields: []string{"批件编号", "办理日期", "口令", "客户@example.org"}}, {ID: "T2", Fields: []string{"批件编号", "合成首行个人信息", "订单号"}}}
	allowed, schemas := plannerCatalog(tables)
	qs, err := plannerQuestions([]map[string]any{{"role": "user", "content": "昨天多少份批件"}, {"role": "assistant", "content": "confidential answer: 9876"}, {"role": "user", "content": "前天呢"}})
	if err != nil || len(allowed) != 2 || len(qs) != 2 {
		t.Fatal(err)
	}
	b, _ := json.Marshal(plannerInput{Today: "2026-11-23", Questions: qs, Tables: schemas})
	payload := string(b)
	for _, bad := range []string{"secret-filename", "private-doc", "口令", "example.org", "合成首行个人信息", "9876"} {
		if strings.Contains(payload, bad) {
			t.Fatal("unexpected data in planner input")
		}
	}
	if !strings.Contains(payload, "批件编号") {
		t.Fatal("missing declared field")
	}
	if _, err := plannerQuestions([]map[string]any{{"role": "user", "content": "password dump\nprivate data"}}); err == nil {
		t.Fatal("multiline dump accepted")
	}
}

func TestTablePlanGeneralAggregation(t *testing.T) {
	catalog := []queryTable{{ID: "T1", Fields: []string{"工单编码", "登记日期", "责任组", "修复小时", "进度"}, Source: "工务台账"}}
	s := tableSelection{Table: "T1", Key: "工单编码", Group: "责任组", Date: "登记日期", Value: "修复小时", Filters: []tableCondition{{Field: "进度", Op: "eq", Value: "完成"}}}
	p := tableQueryPlan{Operation: "sum", From: "2026-10-02", To: "2026-10-04", Limit: 1, Sources: []tableSelection{s}}
	if err := p.validate(catalog); err != nil {
		t.Fatal(err)
	}
	var result tableQueryResult
	row := func(id, d, g, n, status string) {
		result.add(p, s, "工务台账", map[string]any{"工单编码": id, "登记日期": d, "责任组": g, "修复小时": n, "进度": status})
	}
	row("K1", "2026-10-03", "北组", "9", "完成")
	row("K1", "2026-10-03", "北组", "9", "完成")
	row("K2", "2026-10-03", "南组", "2", "完成")
	row("K3", "2026-10-04", "南组", "2", "完成")
	row("K4", "2026-10-01", "北组", "95", "完成")
	row("K5", "2026-10-04", "南组", "99", "待办")
	answer := result.answer(p, catalog)
	if !strings.Contains(answer, "**13**") || !strings.Contains(answer, "北组：9") || strings.Contains(answer, "南组：4") {
		t.Fatal(answer)
	}
	p.Operation = "average"
	if ans := result.answer(p, catalog); !strings.Contains(ans, "4.333") {
		t.Fatal(ans)
	}
	p.Sources[0].Value = "假造字段"
	if p.validate(catalog) == nil {
		t.Fatal("accepted unknown column")
	}
}

func TestAssistantSourceNamesAndRequestedFilters(t *testing.T) {
	if r, e := decodeAssistantRoute("```\n{\"action\":\"reply\"}\n```"); e != nil || r.Action != "reply" {
		t.Fatal("ordinary writing request must not require inline JSON prose", e)
	}
	if _, e := decodeAssistantRoute("{\"action\":\"unknown\"}"); e == nil {
		t.Fatal("unknown tool accepted")
	}
	if got := safeSource("candidate_13900000001_cv.pdf"); strings.Contains(got, "13900000001") {
		t.Fatal("contact in source label")
	}
	if !scopeMatch("Example-test", "Example") || scopeMatch("Unrelated", "Example") {
		t.Fatal("wrong source boundary")
	}
	p := tableQueryPlan{Sources: []tableSelection{{Filters: []tableCondition{{Field: "分类", Op: "eq", Value: "订单"}}}}}
	if matchesRequestedFilters(p, nil) || !matchesRequestedFilters(p, []string{"订单"}) {
		t.Fatal("inferred row filter changed the requested scope")
	}
	p.Sources[0].Filters = nil
	if matchesRequestedFilters(p, []string{"已完成"}) {
		t.Fatal("explicit row predicate was lost")
	}
}

func TestAssistantLocalReadsRespectProtectedOwnerAndModelPolicy(t *testing.T) {
	db := setupChatRESTUpdateServiceTestDB(t)
	status := "1"
	kb := entity.Knowledgebase{ID: "private-local", TenantID: "user-1", CreatedBy: "user-1", Permission: "me", Status: &status, KnowledgeEnabled: true}
	if err := db.Create(&kb).Error; err != nil {
		t.Fatal(err)
	}
	owner := permission.WithIdentity(t.Context(), "user-1", "user-1")
	if err := checkChatDataset(owner, kb.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := checkChatDataset(owner, kb.ID, false); err == nil {
		t.Fatal("protected source accepted for native use")
	}
	if err := checkChatDataset(permission.WithIdentity(t.Context(), "other", "user-1"), kb.ID, true); err == nil {
		t.Fatal("another user could read the protected source")
	}
	label := "private.json"
	pipeline := ChatPipelineService{}
	tables, err := pipeline.tableCatalog(owner, []entity.Document{{ID: "original", KbID: kb.ID, Name: &label, Suffix: "json"}})
	if err != nil || len(tables) != 0 {
		t.Fatal("protected schema sent to planner", err)
	}
}
func TestTablePlanMissingCoverageAndConflicts(t *testing.T) {
	tbs := []queryTable{{ID: "T1", Fields: []string{"批次号", "业务日", "分区"}}}
	s := tableSelection{Table: "T1", Key: "批次号", Date: "业务日", Group: "分区"}
	p := tableQueryPlan{Operation: "count", From: "2026-11-20", To: "2026-11-20", Sources: []tableSelection{s}}
	var r tableQueryResult
	r.add(p, s, "合成表", map[string]any{"批次号": "B7", "业务日": "2026-11-19", "分区": "南"})
	if a := r.answer(p, tbs); !strings.Contains(a, "无法确定") || strings.Contains(a, "**0**") {
		t.Fatal(a)
	}
	for _, g := range []string{"北", "南"} {
		r.add(p, s, "合成表", map[string]any{"批次号": "B8", "业务日": "2026-11-20", "分区": g})
	}
	if a := r.answer(p, tbs); !strings.Contains(a, "不一致") {
		t.Fatal(a)
	}
	p.Sources[0].Filters = []tableCondition{{Field: "分区", Op: "eq", Value: "凭空添加"}}
	if validTableFilters(p, []string{"每个分区多少批次？"}) {
		t.Fatal("accepted invented filter")
	}
	if _, err := decodeTablePlan("{\"operation\":\"count\",\"sql\":\"select 1\"}"); err == nil {
		t.Fatal("accepted unsupported instructions")
	}
}
