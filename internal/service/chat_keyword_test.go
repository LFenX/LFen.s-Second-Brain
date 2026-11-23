package service

import (
	"strings"
	"testing"
	"time"

	"ragflow/internal/entity"
)

func TestKeywordRawTables(t *testing.T) {
	q, err := parseKeywordQuestion("AICS 2026年11月20日有哪些客诉？", time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC))
	if err != nil || q.date != "2026-11-20" || strings.Join(q.terms, ",") != "aics,客诉" {
		t.Fatalf("unexpected query: %+v %v", q, err)
	}
	ts := time.Date(2026, 11, 20, 0, 0, 0, 0, keywordZone).UnixMilli()
	if ts != 1795104000000 {
		t.Fatal(ts)
	}
	raw := `[{"name":"合成明细","id":"sheet","fields":[{"field_name":"日期","type":5},{"field_name":"主题和摘要","type":1}],"records":[{"record_id":"r1","fields":{"日期":1795104000000,"主题和摘要":"合成示例一"}},{"record_id":"r2","fields":{"日期":1795104000000,"主题和摘要":"合成示例二"}},{"record_id":"r3","fields":{"日期":1795190400000,"主题和摘要":"wrong date"}}]},{"name":"页二","rows":[["2026-11-20","合成行"],["2026-11-21","排除"]]}]`
	rows, err := searchKeywordTables(t.Context(), strings.NewReader(raw), "AICS客诉日报.json", q)
	if err != nil || len(rows) != 2 || rows[0].count != 2 || rows[1].count != 1 || !strings.Contains(rows[1].examples[0], "第 1 行") {
		t.Fatalf("rows=%+v err=%v", rows, err)
	}
	q.terms = append(q.terms, "示例二")
	rows, err = searchKeywordTables(t.Context(), strings.NewReader(raw), "AICS客诉日报.json", q)
	if err != nil || rows[0].count != 1 || rows[1].count != 0 {
		t.Fatalf("keyword intersection failed: %+v %v", rows, err)
	}
	if _, err := searchKeywordTables(t.Context(), strings.NewReader(raw[:len(raw)-2]), "broken", q); err == nil {
		t.Fatal("accepted incomplete table")
	}
}

func TestKeywordFollowUp(t *testing.T) {
	msgs := []map[string]any{{"role": "user", "content": "AICS 2026-11-20 客诉"}, {"role": "assistant", "content": keywordAnswerPrefix}, {"role": "user", "content": "其中退款有多少条？"}, {"role": "user", "content": "下一页"}}
	q, err := conversationKeywordQuery(msgs, time.Now())
	if err != nil || q.date != "2026-11-20" || q.page != 1 || strings.Join(q.terms, " ") != "aics 客诉 退款" {
		t.Fatalf("follow-up: %+v %v", q, err)
	}
	msgs = append(msgs, map[string]any{"role": "user", "content": "登录"})
	q, err = conversationKeywordQuery(msgs, time.Now())
	if err != nil || q.date != "" || q.page != 0 || strings.Join(q.terms, " ") != "登录" {
		t.Fatalf("fresh question: %+v %v", q, err)
	}
}

func TestKeywordChatCanBindUnparsedDataset(t *testing.T) {
	db := setupChatRESTUpdateServiceTestDB(t)
	status := string(entity.StatusValid)
	if err := db.Create(&entity.Knowledgebase{ID: "kb-raw", TenantID: "user-1", CreatedBy: "user-1", Name: "Raw", Status: &status}).Error; err != nil {
		t.Fatal(err)
	}
	ctx := serviceTestContext(t, "user-1", "user-1")
	svc := NewChatService()
	created, _, err := svc.Create(ctx, map[string]any{"name": "Keyword chat", "dataset_ids": []string{"kb-raw"}, "prompt_config": map[string]any{"retrieval_mode": "keyword"}})
	if err != nil {
		t.Fatal(err)
	}
	id := created["id"].(string)
	if _, err = svc.PatchChat(ctx, id, map[string]any{"dataset_ids": []string{"kb-raw"}}); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.PatchChat(ctx, id, map[string]any{"prompt_config": map[string]any{"retrieval_mode": "hybrid"}}); err == nil {
		t.Fatal("switch to hybrid accepted a dataset without chunks")
	}
	if _, err = svc.PatchChat(ctx, id, map[string]any{"dataset_ids": []string{"missing"}}); err == nil {
		t.Fatal("accepted out-of-scope dataset")
	}
}

func TestGuideTurnScope(t *testing.T) {
	chat := &entity.Chat{KBIDs: entity.JSONSlice{"guide", "original"}, PromptConfig: entity.JSONMap{"retrieval_mode": "guide", "guide_dataset_id": "guide"}}
	for requested, want := range map[string]string{"": "original", "keyword": "original", "invalid": "original", "guide": "guide"} {
		ids, err := guideTurnDatasets(chat, usesKeywordRetrieval(chat, map[string]any{"retrieval_mode": requested}))
		if err != nil || len(ids) != 1 || ids[0] != want {
			t.Fatalf("mode %q: scope %v, error %v", requested, ids, err)
		}
	}
	chat.KBIDs = entity.JSONSlice{"original"}
	if _, err := guideTurnDatasets(chat, false); err == nil {
		t.Fatal("guide outside chat scope accepted")
	}
}

func TestKeywordAccountRegister(t *testing.T) {
	q, err := parseKeywordQuestion("请问我有几个AI账号", time.Now())
	if err != nil || !q.accounts {
		t.Fatal(q, err)
	}
	register := "开通账号：A@example.invalid\n邮箱账号：b@example.invalid\n账号：a@example.invalid：密码：test-secret\nvendor@example.invalid (supplier)\nb@example.invalid----test-secret\n"
	g, err := countKeywordAccounts(t.Context(), strings.NewReader(register), "AI账号记录.txt")
	answer := formatAccountCounts([]keywordGroup{g})
	if err != nil || g.count != 2 || !strings.Contains(answer, "2 个 AI 账号") || strings.Contains(answer, "@") || strings.Contains(answer, "test-secret") {
		t.Fatal("account count or output redaction failed")
	}
}

func TestKeywordComplaintSummary(t *testing.T) {
	q, err := parseKeywordQuestion("“AICS 11月20日主要有哪些客诉", time.Now())
	if err != nil || !q.summary || strings.Join(q.terms, " ") != "aics 客诉" {
		t.Fatal(q, err)
	}
	g := keywordGroup{source: "AICS客诉日报.json · 明细"}
	for _, c := range []string{"活动", "活动", "其他"} {
		matchKeywordRecord(&g, q, "aics客诉日报", nil, map[string]any{"日期": q.date, "一级分类": c, "邮件编号": "synthetic"}, "r")
	}
	answer := formatKeywordSummary([]keywordGroup{g}, q.date)
	if !strings.Contains(answer, "3 条") || !strings.Contains(answer, "活动：2 条") || !strings.Contains(answer, g.source) || strings.Contains(answer, "synthetic") {
		t.Fatal(answer)
	}
}

func TestKeywordDailyComplaintConversation(t *testing.T) {
	now := time.Date(2026, 11, 22, 17, 0, 0, 0, time.UTC)
	var history []map[string]any
	for _, turn := range []struct {
		text, day, filter string
		recheck           bool
	}{
		{"昨天多少封客诉邮件", "2026-11-22", "", false}, {"前天呢", "2026-11-21", "", false}, {"只有两封吗", "2026-11-21", "", true}, {"其中退款有几封", "2026-11-21", "退款", false}, {"那昨天呢？", "2026-11-22", "退款", false},
	} {
		history = append(history, map[string]any{"role": "user", "content": turn.text})
		q, err := conversationKeywordQuery(history, now)
		if err != nil || !q.mailCount || q.date != turn.day || strings.Join(q.terms, " ") != turn.filter || q.recheck != turn.recheck || q.needsTopic {
			t.Fatalf("%s: %+v %v", turn.text, q, err)
		}
		history = append(history, map[string]any{"role": "assistant", "content": "合成回答"})
	}
	for _, text := range []string{"前天呢", "只有两封吗"} {
		q, err := conversationKeywordQuery([]map[string]any{{"role": "user", "content": text}}, now)
		if err != nil || !q.needsTopic {
			t.Fatalf("contextless %s: %+v", text, q)
		}
	}
	q, err := conversationKeywordQuery(append(history, map[string]any{"role": "user", "content": "请问我有几个AI账号"}), now)
	if err != nil || q.mailCount || q.date != "" || !q.accounts {
		t.Fatal(q, err)
	}
}

func TestKeywordDailyComplaintMailTables(t *testing.T) {
	const raw = `[{"name":"客诉明细","fields":[{"field_name":"邮件编号"},{"field_name":"日期"},{"field_name":"一级分类"}],"records":[{"fields":{"邮件编号":[{"text":"100"}],"日期":1795190400000,"一级分类":"退款"}},{"fields":{"邮件编号":"101","日期":"2026-11-21","一级分类":"登录"}}]},{"name":"Sheet1","rows":[["一级分类","日期","邮件编号"],["退款","2026-11-21",100],["其他","2026-11-21",102],["隐私","2026-11-20",103]]},{"name":"求职与合作邮件","fields":[{"field_name":"邮件编号"},{"field_name":"收件时间"}],"records":[{"fields":{"邮件编号":"104","收件时间":"2026-11-21"}}]},{"name":"Top10","fields":[{"field_name":"日期"},{"field_name":"来信总数"}],"records":[{"fields":{"日期":"2026-11-21","来信总数":3}}]}]`
	for _, tc := range []struct{ day, filter, expected string }{
		{"2026-11-21", "", "**3 封**"}, {"2026-11-21", "退款", "**1 封**"}, {"2026-11-21", "不存在", "**0 封**"}, {"2026-11-22", "", "无法确定当天收到多少封。已收录的最新日期为 2026-11-21"},
	} {
		q := keywordQuery{mailCount: true, date: tc.day}
		if tc.filter != "" {
			q.terms = []string{tc.filter}
		}
		gs, err := searchKeywordTables(t.Context(), strings.NewReader(raw), "AICS客诉日报.json", q)
		if err != nil {
			t.Fatal(err)
		}
		answer := formatComplaintMailCount(gs, q)
		if !strings.Contains(answer, tc.expected) || !strings.Contains(answer, "Sheet1") || strings.Contains(answer, "求职") || strings.Contains(answer, "Top10") || strings.Contains(answer, "隐私") {
			t.Fatal(answer)
		}
	}
}

func TestKeywordCalendar(t *testing.T) {
	now := time.Date(2026, 11, 22, 16, 15, 0, 0, time.UTC)
	for question, date := range map[string]string{"昨天 退款": "2026-11-22", "11月20日 退款": "2026-11-20", "2026/11/20 退款": "2026-11-20"} {
		q, err := parseKeywordQuestion(question, now)
		if err != nil || q.date != date || strings.Join(q.terms, " ") != "退款" {
			t.Fatalf("%s: %+v %v", question, q, err)
		}
	}
	if _, err := parseKeywordQuestion("2026-02-30", now); err == nil {
		t.Fatal("invalid day accepted")
	}
}
