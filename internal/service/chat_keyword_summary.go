package service

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
)

var accountSpelling = strings.NewReplacer(" ", "", "帐", "账", "账户", "账号")
var accountIdentity = regexp.MustCompile(`(?i)^[a-z0-9._%+!'-]+@[a-z0-9.-]+\.[a-z]{2,}`)
var accountLabel = regexp.MustCompile(`^(?:开通账号|登录账号|账号|开通帐号|登录帐号|帐号|账户)\s*[:：]\s*`)

func isAIAccountRegister(name string) bool {
	return strings.Contains(accountSpelling.Replace(strings.ToLower(name)), "ai账号")
}

func accountCountQuestion(question string) bool {
	return isAIAccountRegister(question) && (strings.Contains(question, "几个") || strings.Contains(question, "多少") || strings.Contains(question, "数量"))
}

// Only primary account fields and standalone login records identify a subscription.
// A supplier note, contact address or recovery mailbox is not a separate account.
func countKeywordAccounts(ctx context.Context, r io.Reader, source string) (keywordGroup, error) {
	usernames := map[string]struct{}{}
	g := keywordGroup{source: source}
	reader := bufio.NewReader(r)
	for {
		if err := ctx.Err(); err != nil {
			return g, err
		}
		line, err := reader.ReadString('\n')
		line = strings.TrimSpace(line)
		labeled := accountLabel.MatchString(line)
		if labeled {
			line = accountLabel.ReplaceAllString(line, "")
		}
		id := accountIdentity.FindString(line)
		if !labeled && id != "" {
			rest := strings.TrimSpace(strings.TrimPrefix(line, id))
			if rest != "" && !strings.HasPrefix(rest, "----") && !strings.HasPrefix(rest, "|") {
				id = ""
			}
		}
		if id != "" {
			usernames[strings.ToLower(id)] = struct{}{}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return g, err
		}
	}
	g.count = int64(len(usernames))
	return g, nil
}

func formatAccountCounts(groups []keywordGroup) string {
	if len(groups) == 0 {
		return "已连接的知识库中没有找到可核对的 AI 账号登记。"
	}
	var b strings.Builder
	for _, g := range groups {
		fmt.Fprintf(&b, "《%s》登记了 **%d 个 AI 账号**（按登录标识去重，含历史记录）。\n", keywordExcerpt(g.source), g.count)
	}
	return strings.TrimSpace(b.String())
}

func formatKeywordSummary(groups []keywordGroup, date string) string {
	var b strings.Builder
	for _, g := range groups {
		if len(g.categories) == 0 {
			continue
		}
		keys := make([]string, 0, len(g.categories))
		for k := range g.categories {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			a, b := keys[i], keys[j]
			if g.categories[a] == g.categories[b] {
				return a < b
			}
			return g.categories[a] > g.categories[b]
		})
		if date != "" {
			fmt.Fprintf(&b, "%s ", date)
		}
		fmt.Fprintf(&b, "共 **%d 条**匹配明细。按一级分类统计：\n\n", g.count)
		for _, k := range keys {
			fmt.Fprintf(&b, "- %s：%d 条\n", keywordExcerpt(k), g.categories[k])
		}
		fmt.Fprintf(&b, "\n来源：%s\n\n", keywordExcerpt(g.source))
	}
	return strings.TrimSpace(b.String())
}
