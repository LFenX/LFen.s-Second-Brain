package service

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"ragflow/internal/dao"
	"ragflow/internal/engine"
	"ragflow/internal/engine/types"
	"ragflow/internal/entity"
	modelModule "ragflow/internal/entity/models"
)

// Business data is only consumed by the local tools. The conversational model
// receives user questions and returns an intent, never retrieved passages.
type assistantRoute struct {
	Action   string   `json:"action"`
	Reply    string   `json:"reply,omitempty"`
	Subject  string   `json:"subject,omitempty"`
	Terms    []string `json:"terms,omitempty"`
	Group    bool     `json:"group,omitempty"`
	Limit    int      `json:"limit,omitempty"`
	Values   []string `json:"filter_values,omitempty"`
	Overview bool     `json:"overview,omitempty"`
	Followup bool     `json:"followup,omitempty"`
}

const assistantPrompt = `你是第二大脑里的个人助手。以自然简洁的中文回应。你现在只能看到用户的问题，看不到任何本地文件或答案。以 current_question 为本轮目标，prior_questions 只用于解析追问。选择恰当能力，输出一行 JSON，不要编造本地事实。
• 寒暄、介绍自己、通用知识、建议、写作或制定计划：只输出 {"action":"reply"}。即使有字数或项目数要求，这也是写作任务。正文将在下一步撰写。
• 询问已连接知识库中人物、项目、服务用途、文档的事实或细节：{"action":"lookup","subject":"用户问题中出现的检索对象","overview":true,"terms":["对象关键词","文档中会出现的短词"]}。问用途、概述、职责或主要工作时 overview=true，问特定细节时为 false。提供 4–8 个独立的短词，包含对象本身和原文会使用的词，不把人名或项目名加在每个词前面。
• 要从业务记录中查明细、看某天发生的事情或列出符合条件的条目：{"action":"records","terms":["原问题中明确的对象或筛选词"]}。日期由本机解析，不要把“昨天、哪些、主要、记录”等查询用语当作关键词。
• 询问知识库是否连接、能否连接：{"action":"connection","subject":"所指的库名"}，连接状态由本地读取。
• 只有需要计数、计算、排名或分组时调用统计工具：{"action":"aggregate","group":false,"limit":0,"filter_values":[]}。需要分组、分布或前几名时 group=true，limit 为明确要求的条数，否则为0。filter_values 只包含明确要求的字段取值，例如“华南的已完成订单”取“华南、已完成”。业务对象名称、日期、去重键、分组字段均不属于取值。“按区域统计昨天的工单”取空数组。追问继承仍然适用的筛选条件。
  aggregate 的 terms 填问题原文中描述业务对象的短词，复合名词按成分拆开。比如“维修工单”取“维修、工单”。数据源会按这些词在本地定位。
• 真的无法判断意图时，{"action":"clarify","reply":"一个与用户原话相关的简短澄清问题"}。不要默认追问统计字段。每种动作均可带 followup=true，仅用于省略了指代对象或条件的追问（如“前天呢”“只有两封吗”“它还做什么”）。本句话已给出对象、日期与任务时必须独立理解，忽略以前的条件。`

func assistantModelText(ctx context.Context, driver *modelModule.ChatModel, prompt string, qs []string, tokens int) (string, error) {
	in := struct {
		Previous []string `json:"prior_questions,omitempty"`
		Current  string   `json:"current_question"`
	}{qs[:len(qs)-1], qs[len(qs)-1]}
	b, err := json.Marshal(in)
	if err != nil {
		return "", err
	}
	temperature := 0.
	think := false
	resp, err := driver.ChatWithMessages(ctx, []modelModule.Message{{Role: "system", Content: prompt}, {Role: "user", Content: string(b)}}, &modelModule.ChatConfig{Temperature: &temperature, MaxTokens: &tokens, Thinking: &think}, nil)
	if err != nil {
		return "", err
	}
	if resp == nil || resp.Answer == nil || strings.TrimSpace(*resp.Answer) == "" {
		return "", fmt.Errorf("empty assistant response")
	}
	return strings.TrimSpace(*resp.Answer), nil
}

func decodeAssistantRoute(raw string) (assistantRoute, error) {
	var out assistantRoute
	if strings.HasPrefix(raw, "```") && strings.HasSuffix(raw, "```") {
		_, body, ok := strings.Cut(raw, "\n")
		if ok {
			raw = strings.TrimSpace(strings.TrimSuffix(body, "```"))
		}
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return out, err
	}
	switch out.Action {
	case "reply", "lookup", "records", "connection", "aggregate":
	case "clarify":
		if strings.TrimSpace(out.Reply) == "" || utf8.RuneCountInString(out.Reply) > 400 {
			return out, fmt.Errorf("missing clarification")
		}
	default:
		return out, fmt.Errorf("invalid assistant action")
	}
	if len(out.Terms) > 12 {
		out.Terms = out.Terms[:12]
	}
	return out, nil
}

func assistantDecision(ctx context.Context, driver *modelModule.ChatModel, qs []string, bohemia bool) (assistantRoute, error) {
	c, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	prompt := assistantPrompt
	for attempt := 0; attempt < 2; attempt++ {
		raw, err := assistantModelText(c, driver, prompt, qs, 650)
		if err != nil {
			return assistantRoute{}, err
		}
		choice, err := decodeAssistantRoute(raw)
		if err != nil {
			prompt += " 上一次返回的格式无效。本次只选择动作并输出合法 JSON。撰写和普通聊天只输出 {\"action\":\"reply\"}。"
			continue
		}
		if choice.Action == "reply" {
			if !choice.Followup {
				qs = qs[len(qs)-1:]
			}
			identity := "你是第二大脑里的个人助手。"
			if bohemia {
				identity = "你是波西米亚，第二大脑里的个人助手。"
			}
			choice.Reply, err = assistantModelText(c, driver, identity+"直接用自然中文完成 current_question 请求的对话、建议或写作，遵循用户指定的格式。你只能看到对方的问题，没有读过本地文档。不要编造私人事实、执行结果或连接状态。", qs, 1800)
		}
		return choice, err
	}
	return assistantRoute{}, fmt.Errorf("invalid assistant action")
}

var contactInfo = regexp.MustCompile(`(?i)[\w.%+\-]+@[\w.\-]+\.[a-z]{2,}|1[3-9][0-9]{9}`)
var passageSeparator = regexp.MustCompile(`[\r\n。！？；]+|[\x{e000}-\x{f8ff}]`)
var identifier = regexp.MustCompile(`[a-zA-Z0-9][a-zA-Z0-9_-]*`)
var descriptiveVerb = regexp.MustCompile(`负责|用于|提供|承担|从事|致力于|专注于|负责过|built|provides|responsible for`)

func safeSource(s string) string { return keywordExcerpt(contactInfo.ReplaceAllString(s, "…")) }

type localExcerpt struct {
	text, source string
	score        int
}

func scopeMatch(name, subject string) bool {
	n, s := strings.ToLower(strings.TrimSpace(name)), strings.ToLower(strings.TrimSpace(subject))
	if s == "" || n == "" {
		return false
	}
	if n == s {
		return true
	}
	for _, part := range strings.FieldsFunc(n, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len([]rune(part)) >= 3 && (part == s || (len([]rune(s)) > len([]rune(part)) && strings.Contains(s, part))) {
			return true
		}
	}
	return false
}

func knowledgeNames(ctx context.Context, docs []entity.Document) (map[string]string, error) {
	ids := map[string]bool{}
	var keys []string
	for _, d := range docs {
		if !ids[d.KbID] {
			keys = append(keys, d.KbID)
			ids[d.KbID] = true
		}
	}
	out := map[string]string{}
	if len(keys) == 0 {
		return out, nil
	}
	var rows []entity.Knowledgebase
	if err := dao.DB.WithContext(ctx).Select("id", "name").Where("id in ?", keys).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ID] = r.Name
	}
	return out, nil
}

func (s *ChatPipelineService) localDocumentAnswer(ctx context.Context, docs []entity.Document, route assistantRoute, question string) (string, error) {
	names, err := knowledgeNames(ctx, docs)
	if err != nil {
		return "", err
	}
	subject := strings.ToLower(strings.TrimSpace(route.Subject))
	if !strings.Contains(strings.ToLower(question), subject) {
		subject = ""
	}
	scoped := map[string]bool{}
	var aliases []string
	exactScope := false
	anchors := identifier.FindAllString(strings.ToLower(question), -1)
	for id, name := range names {
		exact := strings.Contains(strings.ToLower(question), strings.ToLower(name))
		if exact {
			exactScope = true
		}
		partial := scopeMatch(name, subject)
		for _, a := range anchors {
			partial = partial || scopeMatch(name, a)
		}
		if partial || exact {
			scoped[id] = true
			aliases = append(aliases, "「"+keywordExcerpt(name)+"」")
		}
	}
	if exactScope {
		for id := range scoped {
			if !strings.Contains(strings.ToLower(question), strings.ToLower(names[id])) {
				delete(scoped, id)
			}
		}
	} else if len(aliases) > 1 {
		sort.Strings(aliases)
		return "我找到了名称相关的" + strings.Join(aliases, "、") + "。你问的是哪份资料里的人或项目？", nil
	}
	var terms []string
	seen := map[string]bool{}
	for _, term := range append(route.Terms, subject) {
		term = strings.ToLower(strings.TrimSpace(term))
		if utf8.RuneCountInString(term) < 2 || utf8.RuneCountInString(term) > 35 || seen[term] {
			continue
		}
		terms = append(terms, term)
		seen[term] = true
	}
	var best []localExcerpt
	for i := range docs {
		d := &docs[i]
		if len(scoped) > 0 && !scoped[d.KbID] {
			continue
		}
		name := *d.Name
		if isAIAccountRegister(name) || unsafeHeader.MatchString(name) && !contactInfo.MatchString(name) || strings.Contains(name, "管理员账号") {
			continue
		}
		suffix := strings.ToLower(strings.TrimPrefix(d.Suffix, "."))
		scoreBase := 0
		titleMatch := false
		for _, a := range anchors {
			if len(a) >= 2 && strings.Contains(strings.ToLower(name), a) && !strings.Contains(strings.ToLower(names[d.KbID]), a) {
				scoreBase += 30
				titleMatch = true
			}
		}
		for _, t := range terms {
			if strings.Contains(strings.ToLower(name), t) {
				scoreBase += 2
			}
		}
		paragraphs := 0
		record := func(body string) {
			for _, part := range passageSeparator.Split(body, -1) {
				raw := strings.TrimSpace(part)
				structured := strings.HasPrefix(raw, "|") || strings.HasPrefix(raw, "#") || strings.HasPrefix(raw, "```")
				part = strings.TrimSpace(strings.TrimLeft(part, "#*-| "))
				if len([]rune(part)) < 9 || strings.Contains(part, "http://") || strings.Contains(part, "https://") || credentialLike.MatchString(part) || unsafeHeader.MatchString(contactInfo.ReplaceAllString(part, "")) {
					continue
				}
				score := 0
				low := strings.ToLower(part)
				for _, t := range terms {
					if strings.Contains(low, t) {
						score += 3
					}
				}
				if !structured {
					paragraphs++
				}
				if route.Overview && !structured {
					if titleMatch && paragraphs == 1 {
						score += 18
					}
					if (exactScope || titleMatch) && descriptiveVerb.MatchString(low) {
						score += 8
					}
				}
				if score == 0 {
					continue
				}
				score += scoreBase
				if len([]rune(part)) >= 24 {
					score++
				}
				best = append(best, localExcerpt{text: keywordExcerpt(contactInfo.ReplaceAllString(part, "…")), source: safeSource(name), score: score})
				if len(best) > 64 {
					sort.SliceStable(best, func(i, j int) bool { return best[i].score > best[j].score })
					best = best[:8]
				}
			}
		}
		switch suffix {
		case "md", "mdx", "txt":
			r, e := openKeywordOriginal(ctx, d)
			if e != nil {
				return "", e
			}
			scanner := bufio.NewScanner(r)
			scanner.Buffer(make([]byte, 32768), 8<<20)
			for scanner.Scan() {
				if e = ctx.Err(); e != nil {
					break
				}
				record(scanner.Text())
			}
			readErr := scanner.Err()
			r.Close()
			if e != nil {
				return "", e
			}
			if readErr != nil {
				return "", readErr
			}
		default:
			if d.ChunkNum == 0 {
				continue
			}
			kb, e := s.kbDAO.GetByID(ctx, dao.DB, d.KbID)
			if e != nil {
				return "", e
			}
			eng := engine.Get()
			if eng == nil {
				return "", fmt.Errorf("search index unavailable")
			}
			for offset := 0; ; offset += 100 {
				hits, e := eng.Search(ctx, &types.SearchRequest{IndexNames: []string{"ragflow_" + kb.TenantID}, KbIDs: []string{d.KbID}, Filter: map[string]any{"doc_id": d.ID, "available_int": 1, "must_not": map[string]any{"exists": "compile_kwd"}}, SelectFields: []string{"content_with_weight"}, Offset: offset, Limit: 100, OrderBy: (&types.OrderByExpr{}).Asc("chunk_order_int").Asc("page_num_int").Asc("top_int").Desc("create_timestamp_flt")})
				if e != nil {
					return "", e
				}
				for _, hit := range hits.Chunks {
					if body, ok := hit["content_with_weight"].(string); ok {
						record(body)
					}
				}
				if len(hits.Chunks) < 100 {
					break
				}
			}
		}
	}
	sort.SliceStable(best, func(i, j int) bool { return best[i].score > best[j].score })
	if len(best) == 0 {
		return "我在已连接文档里没有找到能直接回答这句话的段落。你可以补充资料名或对象的全称，我会按这个范围再查。", nil
	}
	var passages, sources []string
	used := map[string]bool{}
	for _, b := range best {
		if used[b.text] {
			continue
		}
		used[b.text] = true
		passages = append(passages, b.text)
		if !used["src:"+b.source] {
			sources = append(sources, b.source)
			used["src:"+b.source] = true
		}
		if len(passages) == 2 {
			break
		}
	}
	var intro string
	if len(scoped) == 1 {
		for id := range scoped {
			intro = "从「" + keywordExcerpt(names[id]) + "」的资料看，"
		}
	}
	return intro + strings.Join(passages, "。\n\n") + "。\n\n本地来源：" + strings.Join(sources, "；"), nil
}

func localConnectionAnswer(ctx context.Context, docs []entity.Document, subject string) (string, error) {
	names, err := knowledgeNames(ctx, docs)
	if err != nil {
		return "", err
	}
	for _, n := range names {
		if scopeMatch(n, subject) {
			return "「" + keywordExcerpt(n) + "」已经连接，可以直接问里面的资料。", nil
		}
	}
	return "当前聊天还没有连接这个知识库。打开知识库选择器即可添加，有 Markdown 或文本原件的库可以直接做关键词检索。", nil
}
