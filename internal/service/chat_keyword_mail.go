package service

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

var mailQuantity = regexp.MustCompile(`(?:一共|总共|共有|有)?(?:多少|几)(?:封|条|个)?|总数|数量|总量|客诉量`)
var countConfirmation = regexp.MustCompile(`^(?:你确定|确定|真的|难道|那)?(?:就只有|只有|就这|就是|才|就|有|仅有|总共|一共|不止|是)?\s*[零〇一二两三四五六七八九十百千万0-9]+\s*(?:封|条)(?:邮件|客诉)?(?:了|吗|么|吧|对吗|对吧|而已)?[？?！!。\s]*$|^(?:确定吗|确定么|再核对一下|再确认一下|你确定吗)[？?！!。\s]*$`)
var dateContinuation = regexp.MustCompile(`^(?:那|那么|换成)?\s*(?:的?呢|怎么样)?[？?。！!\s]*$`)
var complaintMailWords = strings.NewReplacer("客诉邮件", " ", "投诉邮件", " ", "邮件客诉", " ", "客诉", " ", "投诉", " ", "邮件", " ", "来信", " ", "共收到", " ", "收到了", " ", "收到", " ", "有几封", " ", "共计", " ", "总计", " ", "共有", " ", "一共", " ", "总共", " ", "统计一下", " ", "统计", " ", "分别", " ", "其中", " ", "呢", " ", "吗", " ")

func mentionsComplaintMail(s string) bool {
	return strings.Contains(s, "客诉") || strings.Contains(s, "投诉")
}

func mailFilterText(s string) string {
	return complaintMailWords.Replace(mailQuantity.ReplaceAllString(s, " "))
}

func mailFilterTerms(terms []string) []string {
	return strings.Fields(mailFilterText(strings.Join(terms, " ")))
}

type complaintMailColumns struct {
	id, date int
	dateName string
	valid    bool
}

func complaintMailSchema(document, table string, names []string) complaintMailColumns {
	c := complaintMailColumns{id: slices.Index(names, "邮件编号"), date: slices.Index(names, "日期"), dateName: "日期"}
	if c.date < 0 {
		c.dateName = "收件时间"
		c.date = slices.Index(names, c.dateName)
	}
	// The same report can also contain hiring mail and aggregated topic tables.
	c.valid = c.id >= 0 && c.date >= 0 && (mentionsComplaintMail(table) || (mentionsComplaintMail(document) && slices.Contains(names, "一级分类")))
	return c
}

type complaintMailCount struct {
	ids       map[string]struct{}
	latest    string
	hasDate   bool
	missingID bool
}

func (m *complaintMailCount) record(q keywordQuery, scope string, id, date, value any) {
	day := keywordRecordDate(date)
	if _, err := time.Parse(time.DateOnly, day); err != nil {
		return
	}
	if day > m.latest {
		m.latest = day
	}
	if q.date != "" && q.date != day {
		return
	}
	m.hasDate = true
	if len(q.terms) > 0 && !q.matches(scope, strings.ToLower(keywordCellText(value))) {
		return
	}
	key := strings.TrimSpace(keywordCellText(id))
	if key == "" {
		m.missingID = true
		return
	}
	if m.ids == nil {
		m.ids = map[string]struct{}{}
	}
	m.ids[key] = struct{}{}
}

func formatComplaintMailCount(groups []keywordGroup, q keywordQuery) string {
	ids := map[string]struct{}{}
	var sources []string
	var latest string
	var hasDate, missingID bool
	for _, g := range groups {
		m := g.mail
		if m == nil {
			continue
		}
		sources = append(sources, keywordExcerpt(g.source))
		if m.latest > latest {
			latest = m.latest
		}
		hasDate = hasDate || m.hasDate
		missingID = missingID || m.missingID
		for id := range m.ids {
			ids[id] = struct{}{}
		}
	}
	if len(sources) == 0 {
		return "已连接的知识库里没有找到带邮件编号和日期的客诉明细表，无法核实邮件数量。"
	}
	sort.Strings(sources)
	var b strings.Builder
	if q.recheck {
		b.WriteString("重新核对结果：")
	}
	switch {
	case latest == "":
		b.WriteString("已连接的客诉明细表没有可核对的日期，无法确定邮件数量。")
	case q.date != "" && !hasDate:
		fmt.Fprintf(&b, "%s 的客诉明细尚无记录，无法确定当天收到多少封。已收录的最新日期为 %s。", q.date, latest)
	default:
		period := q.date
		if period == "" {
			period = "截至 " + latest
		}
		filter := ""
		if len(q.terms) > 0 {
			filter = "匹配「" + keywordExcerpt(strings.Join(q.terms, " ")) + "」的"
		}
		fmt.Fprintf(&b, "%s 已收录%s客诉邮件 **%d 封**（按邮件编号去重）。", period, filter, len(ids))
		if missingID {
			b.WriteString("另有匹配明细缺少邮件编号，未计入。")
		}
	}
	fmt.Fprintf(&b, "\n\n来源：%s", strings.Join(slices.Compact(sources), "；"))
	return b.String()
}
