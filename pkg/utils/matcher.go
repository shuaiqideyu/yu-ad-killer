package utils

import (
	"log"
	"regexp"
	"strings"
	"sync"
	"unicode"

	"github.com/longbridgeapp/opencc"
	"golang.org/x/text/unicode/norm"
)

var (
	t2sOnce          sync.Once
	t2s              *opencc.OpenCC
	keywordFoldCache sync.Map
	// 连续的数字和字母 o。广告把 0 写成 o，例如 99oo、9ooo、99o、1o0。
	obfuscatedAmountRe = regexp.MustCompile(`[0-9o]+`)
	// 长得像 o、但不是拉丁字母的字符，先折成 o。全角由 NFKC 处理。
	obfuscatedOReplacer = strings.NewReplacer(
		"о", "o", "О", "o", // 西里尔
		"ο", "o", "Ο", "o", // 希腊
		"ᴏ", "o", "ₒ", "o", "ᵒ", "o",
		"∘", "o", "○", "o", "◦", "o",
	)
)

// ObfuscatedAmountReason 是消息里用字母 o 冒充 0 时写入封禁原因的句子。昵称和简介不使用这条。
const ObfuscatedAmountReason = "金额用字母o代替0"

// ObfuscatedAmount 找出数字和字母 o 混在一起的一段。纯数字如 1000、00、2000 不算。
// 消息里还要有中文。没有中文的串，例如兑换码里夹了 o 和数字，不算。
// 只看消息正文。顺序不限，99oo、9ooo、99o、1o0 都算。
func ObfuscatedAmount(text string) string {
	if text == "" {
		return ""
	}
	folded := norm.NFKC.String(text)
	if !containsHan(folded) {
		return ""
	}
	text = strings.ToLower(obfuscatedOReplacer.Replace(folded))
	for _, tok := range obfuscatedAmountRe.FindAllString(text, -1) {
		if obfuscatedAmountToken(tok) {
			return tok
		}
	}
	return ""
}

func obfuscatedAmountToken(tok string) bool {
	if len(tok) < 2 {
		return false
	}
	hasDigit := false
	hasO := false
	for i := 0; i < len(tok); i++ {
		switch tok[i] {
		case 'o':
			hasO = true
		default:
			if tok[i] < '0' || tok[i] > '9' {
				return false
			}
			hasDigit = true
		}
	}
	return hasDigit && hasO
}

func containsHan(text string) bool {
	for _, r := range text {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func t2sConverter() *opencc.OpenCC {
	t2sOnce.Do(func() {
		cc, err := opencc.New("t2s")
		if err != nil {
			log.Printf("[关键词] 简繁转换初始化失败,仅做大小写/兼容字折叠: %v", err)
			return
		}
		t2s = cc
	})
	return t2s
}

// MatchKeyword 关键词匹配：英文不区分大小写/全角，中文不区分简繁，兼容字按 Unicode 折叠。
// 词尾一个 * 表示按字符顺序匹配，中间可以隔开。苹果* 命中苹。果，不命中果苹。
func MatchKeyword(text string, keywords []string) (bool, string) {
	if text == "" || len(keywords) == 0 {
		return false, ""
	}

	foldedText := KeywordFold(text)

	for _, keyword := range keywords {
		if keyword == "" {
			continue
		}
		if KeywordMatches(foldedText, cachedKeywordFold(keyword)) {
			return true, keyword
		}
	}

	return false, ""
}

// KeywordContains 判断词条里是否含有查询词。比较前先折叠，大小写、全角和简繁算同一个。
func KeywordContains(word, query string) bool {
	q := strings.TrimSpace(query)
	w := strings.TrimSpace(word)
	if q == "" || w == "" {
		return false
	}
	return strings.Contains(KeywordFold(w), KeywordFold(q))
}

// KeywordMatches 用已经折好的正文和词比较。词尾 * 走顺序匹配，其余走包含。
func KeywordMatches(foldedText, foldedKeyword string) bool {
	if foldedText == "" || foldedKeyword == "" {
		return false
	}
	if pattern, ok := orderedPattern(foldedKeyword); ok {
		return orderedContains(foldedText, pattern)
	}
	return strings.Contains(foldedText, foldedKeyword)
}

func orderedPattern(foldedKeyword string) (string, bool) {
	if !strings.HasSuffix(foldedKeyword, "*") {
		return "", false
	}
	pattern := strings.TrimSpace(strings.TrimSuffix(foldedKeyword, "*"))
	if pattern == "" {
		return "", false
	}
	return pattern, true
}

// orderedContains 要求 pattern 的每个字符按顺序出现在 text 里，中间可以有别的字符。
func orderedContains(text, pattern string) bool {
	rest := text
	for _, r := range pattern {
		i := strings.IndexRune(rest, r)
		if i < 0 {
			return false
		}
		rest = rest[i+len(string(r)):]
	}
	return pattern != ""
}

// KeywordFold 把关键词/文本折成同一比较形态：NFKC 兼容字、繁体→简体、英文小写
func KeywordFold(s string) string {
	s = norm.NFKC.String(s)
	if cc := t2sConverter(); cc != nil {
		if out, err := cc.Convert(s); err == nil {
			s = out
		}
	}
	return strings.ToLower(s)
}

// cachedKeywordFold 缓存关键词折叠结果。词表稳定，消息正文不进这张表，避免无界增长。
func cachedKeywordFold(keyword string) string {
	if keyword == "" {
		return ""
	}
	if folded, ok := keywordFoldCache.Load(keyword); ok {
		return folded.(string)
	}
	folded := KeywordFold(keyword)
	actual, _ := keywordFoldCache.LoadOrStore(keyword, folded)
	return actual.(string)
}

// SameKeyword 两个词在折叠后是否视为同一关键词
func SameKeyword(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return KeywordFold(a) == KeywordFold(b)
}

// MatchAnyBio 匹配任意一个简介
func MatchAnyBio(bios []string, keywords []string) (bool, string, string) {
	for _, bio := range bios {
		if matched, keyword := MatchKeyword(bio, keywords); matched {
			return true, keyword, bio
		}
	}
	return false, "", ""
}
