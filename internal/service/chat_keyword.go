package service

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"ragflow/internal/dao"
	"ragflow/internal/engine"
	"ragflow/internal/entity"
	"ragflow/internal/permission"
	"ragflow/internal/service/nlp"
	"ragflow/internal/storage"
)

// Guide chats keep the built-in guide and connected originals in different retrieval paths.
func supportsUnparsedDatasets(mode any) bool { return mode == "keyword" || mode == "guide" }

func usesKeywordRetrieval(chat *entity.Chat, kwargs map[string]any) bool {
	mode := chat.PromptConfig["retrieval_mode"]
	return mode == "keyword" || (mode == "guide" && kwargs["retrieval_mode"] != "guide")
}

func guideTurnDatasets(chat *entity.Chat, local bool) (entity.JSONSlice, error) {
	guide, _ := chat.PromptConfig["guide_dataset_id"].(string)
	var scope entity.JSONSlice
	found := false
	for _, value := range chat.KBIDs {
		id, ok := value.(string)
		if !ok || id == "" {
			continue
		}
		isGuide := id == guide
		found = found || isGuide
		if isGuide != local {
			scope = append(scope, id)
		}
	}
	if !found {
		return nil, fmt.Errorf("波西米亚的使用说明未连接")
	}
	return scope, nil
}

const keywordAnswerPrefix = "本地关键词检索"
const keywordExampleLimit = 5

var keywordDate = regexp.MustCompile(`(?:([12][0-9]{3})[-/.年])?([0-9]{1,2})[-/.月]([0-9]{1,2})[日号]?`)
var keywordPhrases = strings.NewReplacer("请帮我", " ", "帮我", " ", "查一下", " ", "查询", " ", "查找", " ", "请问", " ", "主要", " ", "汇总", " ", "有哪些", " ", "有多少条", " ", "有多少", " ", "是多少", " ", "多少条", " ", "列出", " ", "其中", " ", "那天", " ", "同一天", " ", "有几条", " ", "包含", " ", "关于", " ", "当天", " ", "这一天", " ", "的", " ")
var keywordZone = time.FixedZone("Asia/Shanghai", 8*60*60)

type keywordQuery struct {
	terms      []string
	date       string
	summary    bool
	accounts   bool
	mailCount  bool
	recheck    bool
	needsTopic bool
	page       int
}

func parseKeywordQuestion(question string, now time.Time) (keywordQuery, error) {
	q := keywordQuery{summary: strings.Contains(question, "主要") || strings.Contains(question, "汇总") || strings.Contains(strings.ToLower(question), "top")}
	now = now.In(keywordZone)
	if m := keywordDate.FindStringSubmatch(question); m != nil {
		year := now.Year()
		if m[1] != "" {
			year, _ = strconv.Atoi(m[1])
		}
		month, _ := strconv.Atoi(m[2])
		day, _ := strconv.Atoi(m[3])
		d := time.Date(year, time.Month(month), day, 0, 0, 0, 0, keywordZone)
		if d.Year() != year || int(d.Month()) != month || d.Day() != day {
			return q, fmt.Errorf("请输入有效日期")
		}
		q.date = d.Format(time.DateOnly)
		question = strings.Replace(question, m[0], " ", 1)
	} else {
		for offset, word := range []string{"今天", "昨天", "前天"} {
			if strings.Contains(question, word) {
				q.date = now.AddDate(0, 0, -offset).Format(time.DateOnly)
				question = strings.ReplaceAll(question, word, " ")
				break
			}
		}
	}
	if accountCountQuestion(question) {
		q.accounts = true
		q.terms = []string{"ai账号"}
		return q, nil
	}
	if q.date != "" && dateContinuation.MatchString(strings.TrimSpace(question)) {
		q.needsTopic = strings.Contains(question, "呢") || strings.Contains(question, "怎么样")
		return q, nil
	}
	if mentionsComplaintMail(question) && mailQuantity.MatchString(question) {
		q.mailCount = true
		question = mailFilterText(question)
	}
	q.terms = strings.FieldsFunc(keywordPhrases.Replace(strings.ToLower(question)), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) })
	return q, nil
}

// Follow-up turns inherit filters only when the user refers to the preceding search.
func conversationKeywordQuery(messages []map[string]any, now time.Time) (keywordQuery, error) {
	var q keywordQuery
	for i, message := range messages {
		if message["role"] != "user" {
			continue
		}
		text, err := NormalizeOpenAIMessageContent(message["content"])
		if err != nil {
			return q, err
		}
		text = strings.TrimSpace(text)
		if text == "下一页" || strings.EqualFold(text, "next page") {
			q.page++
			continue
		}
		if countConfirmation.MatchString(text) {
			if !q.mailCount && !mentionsComplaintMail(strings.Join(q.terms, " ")) {
				if !q.accounts {
					q = keywordQuery{needsTopic: true}
				}
				continue
			}
			q.terms = mailFilterTerms(q.terms)
			q.mailCount = true
			q.recheck = true
			q.page = 0
			continue
		}
		next, err := parseKeywordQuestion(text, now)
		if err != nil {
			if i == len(messages)-1 {
				return next, err
			}
			q = keywordQuery{}
			continue
		}
		if q.mailCount && next.date != "" && !next.accounts && !next.mailCount && strings.Contains(text, "封") && mailQuantity.MatchString(text) {
			next.terms = mailFilterTerms(next.terms)
			if len(next.terms) > 0 {

				next.mailCount = true
			}
		}
		if next.date != "" && !next.summary && len(next.terms) == 0 && !next.mailCount && !next.accounts && (len(q.terms) > 0 || q.mailCount) {
			q.date, q.page, q.recheck = next.date, 0, false
			continue
		}
		if strings.HasPrefix(text, "其中") || strings.Contains(text, "当天") || strings.Contains(text, "那天") || strings.Contains(text, "同一天") {
			next.terms = append(q.terms, next.terms...)
			if q.mailCount || (mentionsComplaintMail(strings.Join(q.terms, " ")) && strings.Contains(text, "封") && mailQuantity.MatchString(text)) {
				next.mailCount = true
				next.terms = mailFilterTerms(next.terms)
			}
			if next.date == "" {
				next.date = q.date
			}
		}
		q = next
	}
	return q, nil
}

func (q keywordQuery) matches(scope, text string) bool {
	for _, term := range q.terms {
		if !strings.Contains(scope, term) && !strings.Contains(text, term) {
			return false
		}
	}
	return true
}

type keywordGroup struct {
	source     string
	count      int64
	offset     int64
	examples   []string
	categories map[string]int
	mail       *complaintMailCount
}

func (g *keywordGroup) hit(sample string) {
	g.count++
	if g.count > g.offset && len(g.examples) < keywordExampleLimit {
		g.examples = append(g.examples, keywordExcerpt(sample))
	}
}

func keywordExcerpt(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > 190 {
		s = string(r[:190]) + "…"
	}
	// Original strings are evidence. Prevent source markup from becoming links or images in chat.
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "[", "\\[", "]", "\\]", "*", "\\*", "`", "\\`").Replace(s)
}

func (s *ChatPipelineService) keywordChat(ctx context.Context, chat *entity.Chat, kbIDs []string, messages []map[string]any, stream bool, kwargs map[string]any) (<-chan AsyncChatResult, error) {
	last := messages[len(messages)-1]
	q, err := conversationKeywordQuery(messages, time.Now())
	if err != nil {
		return nil, err
	}
	// An active metadata policy must never silently widen the search.
	if f := normalizeMetaDataFilter(chat.MetaDataFilter); f["method"] != nil && f["method"] != "" && f["method"] != "disabled" {
		return nil, fmt.Errorf("启用元数据过滤的助手不能查询原件，请使用独立的关键词助手")
	}
	var ids []string
	if v := kwargs["doc_ids"]; v != nil {
		if text, ok := v.(string); ok {
			if strings.TrimSpace(text) != "" {
				ids = strings.Split(text, ",")
			}
		} else {
			var valid bool
			ids, valid = stringListFromValue(v)
			if !valid {
				return nil, fmt.Errorf("invalid document selection")
			}
		}
	}
	if v, ok := last["doc_ids"]; ok && v != nil {
		var valid bool
		ids, valid = stringListFromValue(v)
		if !valid {
			return nil, fmt.Errorf("invalid document selection")
		}
	}
	docs, err := accessibleKeywordDocuments(ctx, kbIDs, ids)
	if err != nil {
		return nil, err
	}
	var answer string
	planned := false
	if !q.accounts && tablePlannerEnabled(chat.ID) {
		answer, planned, err = s.plannedTableAnswer(ctx, chat, docs, messages)
		if err != nil {
			return nil, err
		}
	}
	switch {
	case planned:
		// The checked plan has already produced the answer.
	case len(kbIDs) == 0 && chat.PromptConfig["retrieval_mode"] == "guide":
		answer = "请点击波西米亚面板的「知识库」按钮，连接存放这份资料的知识库，再重新提问。"
	case len(kbIDs) == 0:
		answer = "请先在助手设置中选择知识库。"
	case q.needsTopic:
		answer = "请说明要核对的资料，例如「11月21日有多少封客诉邮件」。"
	case !q.mailCount && len(q.terms) == 0 && q.date == "":
		answer = "请输入日期或关键词。"
	default:
		answer, err = s.searchKeywordDocuments(ctx, docs, q)
		if err != nil {
			return nil, err
		}
	}
	if !planned {
		answer = keywordAnswerPrefix + "\n\n" + answer
	}
	out := make(chan AsyncChatResult, 2)
	if stream {
		out <- AsyncChatResult{Answer: answer}
	}
	out <- AsyncChatResult{Answer: answer, Final: true, AnswerIsAuthoritative: true}
	close(out)
	return out, nil
}

// A local keyword tool only reads originals. A domain that disallows model use still requires its separate, owner-scoped read permission.
func checkChatDataset(ctx context.Context, id string, local bool) error {
	checker := permission.NewDatabaseChecker(dao.DB)
	ref := permission.ResourceRef{Kind: permission.ResourceKindDataset, ID: id}
	err := checker.CheckResource(ctx, ref, permission.OperationUse)
	if local && errors.Is(err, permission.ErrKnowledgeModelUseDenied) {
		return checker.CheckResource(ctx, ref, permission.OperationRead)
	}
	return err
}

func accessibleKeywordDocuments(ctx context.Context, kbIDs, ids []string) ([]entity.Document, error) {
	if len(kbIDs) == 0 {
		return nil, nil
	}
	query := dao.DB.WithContext(ctx).Where("kb_id IN ? AND status = ?", kbIDs, string(entity.StatusValid))
	if len(ids) > 0 {
		query = query.Where("id IN ?", ids)
	}
	var docs []entity.Document
	if err := query.Select("id", "kb_id", "name", "location", "source_type", "suffix", "size", "chunk_num", "content_hash", "update_time").Order("kb_id, id").Find(&docs).Error; err != nil {
		return nil, err
	}
	permitted := docs[:0]
	for _, doc := range docs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if doc.Name == nil {
			continue
		}
		if err := CheckDocumentAccess(ctx, doc.ID, doc.KbID, permission.OperationRead); err != nil {
			if errors.Is(err, permission.ErrPermissionDenied) || errors.Is(err, permission.ErrMembershipNotFound) {
				continue
			}
			return nil, err
		}
		permitted = append(permitted, doc)
	}
	return permitted, nil
}

func (s *ChatPipelineService) searchKeywordDocuments(ctx context.Context, docs []entity.Document, q keywordQuery) (string, error) {
	var groups []keywordGroup
	var unsupported int
	for _, doc := range docs {
		if q.mailCount && !strings.EqualFold(strings.TrimPrefix(doc.Suffix, "."), "json") {
			continue
		}
		isRegister := isAIAccountRegister(*doc.Name)
		if q.accounts != isRegister {
			continue
		}
		var found []keywordGroup
		var err error
		switch strings.ToLower(strings.TrimPrefix(doc.Suffix, ".")) {
		case "txt", "md", "mdx", "csv", "tsv", "json":
			found, err = s.keywordOriginal(ctx, &doc, q)
		default:
			if isRegister || doc.ChunkNum == 0 {
				unsupported++
				continue
			}
			found, err = s.keywordChunks(ctx, &doc, q)
		}
		if err != nil {
			return "", fmt.Errorf("未能完成文件 %q 的关键词检索: %w", *doc.Name, err)
		}
		for _, g := range found {
			if g.count > 0 || q.accounts || g.mail != nil {
				groups = append(groups, g)
			}
		}
	}
	sort.SliceStable(groups, func(i, j int) bool { return groups[i].count > groups[j].count })
	var b strings.Builder
	if q.mailCount {
		return formatComplaintMailCount(groups, q), nil
	}
	if q.accounts {
		return formatAccountCounts(groups), nil
	}
	if q.summary {
		if answer := formatKeywordSummary(groups, q.date); answer != "" {
			return answer, nil
		}
	}
	if q.date != "" {
		fmt.Fprintf(&b, "日期 %s（北京时间）\n\n", q.date)
	}
	if len(groups) == 0 {
		b.WriteString("没有匹配的记录。")
	}
	for i, g := range groups {
		if i >= 15 {
			fmt.Fprintf(&b, "另有 %d 组命中，可添加关键词缩小范围。", len(groups)-i)
			break
		}
		fmt.Fprintf(&b, "**%s** · %d 条", keywordExcerpt(g.source), g.count)
		if len(g.examples) == 0 && g.offset >= g.count {
			b.WriteString("（本页已无更多结果）")
		} else if g.count > int64(len(g.examples)) && len(g.examples) > 0 {
			fmt.Fprintf(&b, "（显示第 %d–%d 条）", g.offset+1, g.offset+int64(len(g.examples)))
		}
		b.WriteString("\n")
		for _, v := range g.examples {
			fmt.Fprintf(&b, "- %s\n", v)
		}
		b.WriteString("\n")
	}
	for _, g := range groups {
		if g.count > g.offset+int64(keywordExampleLimit) {
			b.WriteString("回复「下一页」可继续查看。\n")
			break
		}
	}
	if unsupported > 0 {
		fmt.Fprintf(&b, "\n另有 %d 份文件为未解析的其他格式，本次未检索其正文。", unsupported)
	}
	return strings.TrimSpace(b.String()), nil
}

func openKeywordOriginal(ctx context.Context, doc *entity.Document) (io.ReadCloser, error) {
	bucket, key, err := dao.GetDocumentStorageAddress(ctx, dao.DB, doc)
	if err != nil {
		return nil, err
	}
	store := storage.GetStorageFactory().GetStorage()
	if store == nil {
		return nil, fmt.Errorf("storage unavailable")
	}
	if opener, ok := store.(interface {
		OpenObject(context.Context, string, string) (io.ReadCloser, error)
	}); ok {
		return opener.OpenObject(ctx, bucket, key)
	}
	data, err := store.Get(ctx, bucket, key)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (s *ChatPipelineService) keywordOriginal(ctx context.Context, doc *entity.Document, q keywordQuery) ([]keywordGroup, error) {
	r, err := openKeywordOriginal(ctx, doc)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	if isAIAccountRegister(*doc.Name) {
		if !q.accounts {
			return nil, nil
		}
		g, err := countKeywordAccounts(ctx, r, *doc.Name)
		return []keywordGroup{g}, err
	}
	sourceOnly, err := s.MetadataSvc.DocumentSourceOnly(ctx, doc)
	if err != nil {
		return nil, err
	}
	if sourceOnly {
		return searchKeywordTables(ctx, r, *doc.Name, q)
	}
	if q.mailCount {
		return nil, nil
	}
	scope := strings.ToLower(*doc.Name)
	group := keywordGroup{source: *doc.Name, offset: int64(q.page * keywordExampleLimit)}
	reader := bufio.NewReader(r)
	for line := 1; ; line++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		text, err := reader.ReadString('\n')
		lower := strings.ToLower(text)
		if strings.TrimSpace(text) != "" && (q.date == "" || strings.Contains(lower, q.date)) && q.matches(scope, lower) {
			group.hit(fmt.Sprintf("第 %d 行 · %s", line, text))
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	return []keywordGroup{group}, nil
}

func (s *ChatPipelineService) keywordChunks(ctx context.Context, doc *entity.Document, q keywordQuery) ([]keywordGroup, error) {
	kb, err := s.kbDAO.GetByID(ctx, dao.DB, doc.KbID)
	if err != nil {
		return nil, err
	}
	eng := engine.Get()
	if eng == nil {
		return nil, fmt.Errorf("search index unavailable")
	}
	terms := append([]string{}, q.terms...)
	if q.date != "" {
		terms = append(terms, q.date)
	}
	hits, err := nlp.NewRetrievalService(eng, dao.NewDocumentDAO()).Search(ctx, &nlp.RetrievalSearchRequest{Question: strings.Join(terms, " "), TenantIDs: []string{kb.TenantID}, KbIDs: []string{doc.KbID}, DocIDs: []string{doc.ID}, Page: q.page + 1, PageSize: keywordExampleLimit})
	if err != nil {
		return nil, err
	}
	group := keywordGroup{source: *doc.Name, count: hits.Total, offset: int64(q.page * keywordExampleLimit)}
	for _, chunk := range hits.Chunks {
		if body, ok := chunk["content_with_weight"].(string); ok {
			group.examples = append(group.examples, keywordExcerpt(body))
		}
	}
	return []keywordGroup{group}, nil
}
