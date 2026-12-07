package utils

import "testing"

func TestMatchKeywordEnglishFold(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		keywords []string
		want     bool
		wantKw   string
	}{
		{"小写命中大写词", "join vip group", []string{"VIP"}, true, "VIP"},
		{"大写命中小写词", "JOIN VIP GROUP", []string{"vip"}, true, "vip"},
		{"全角英文命中半角词", "加我ＶＩＰ群", []string{"vip"}, true, "vip"},
		{"半角词命中全角消息", "加我vip群", []string{"ＶＩＰ"}, true, "ＶＩＰ"},
		{"繁体命中简体词", "加我廣告群", []string{"广告"}, true, "广告"},
		{"简体命中繁体词", "加我广告群", []string{"廣告"}, true, "廣告"},
		{"异体群字", "进羣聊", []string{"群"}, true, "群"},
		{"中文不受影响", "加我广告群", []string{"广告"}, true, "广告"},
		{"不相关", "hello", []string{"vip"}, false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, kw := MatchKeyword(c.text, c.keywords)
			if got != c.want || kw != c.wantKw {
				t.Fatalf("MatchKeyword(%q,%v)=(%v,%q), 期望 (%v,%q)", c.text, c.keywords, got, kw, c.want, c.wantKw)
			}
		})
	}
}

func TestMatchKeywordOrderedWildcard(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		keywords []string
		want     bool
		wantKw   string
	}{
		{"顺序隔开", "来看苹。果啊", []string{"苹果*"}, true, "苹果*"},
		{"顺序紧挨", "我爱苹果", []string{"苹果*"}, true, "苹果*"},
		{"中间夹字", "苹x果", []string{"苹果*"}, true, "苹果*"},
		{"逆序不命中", "果苹", []string{"苹果*"}, false, ""},
		{"逆序隔开不命中", "果。苹", []string{"苹果*"}, false, ""},
		{"没星号不隔开", "苹。果", []string{"苹果"}, false, ""},
		{"没星号整段仍命中", "我爱苹果", []string{"苹果"}, true, "苹果"},
		{"繁体词命中简体拆开", "苹。果", []string{"蘋果*"}, true, "蘋果*"},
		{"星号前有空格", "苹。果", []string{"苹果 *"}, true, "苹果 *"},
		{"只有星号", "苹。果", []string{"*"}, false, ""},
		{"英文顺序", "a.b.c", []string{"ABC*"}, true, "ABC*"},
		{"英文逆序", "cba", []string{"ABC*"}, false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, kw := MatchKeyword(c.text, c.keywords)
			if got != c.want || kw != c.wantKw {
				t.Fatalf("MatchKeyword(%q,%v)=(%v,%q), 期望 (%v,%q)", c.text, c.keywords, got, kw, c.want, c.wantKw)
			}
		})
	}
	if SameKeyword("苹果*", "苹果") {
		t.Fatal("苹果* 与 苹果 不是同一个词")
	}
	if !SameKeyword("苹果*", "蘋果*") {
		t.Fatal("苹果* 与 蘋果* 应视为同一个词")
	}
}

func TestObfuscatedAmount(t *testing.T) {
	hits := []string{"赚1ooo元", "一天１ｏｏｏ", "支付宝微信来收钱 1小时搞 99oo", "收钱99\u043e\u043e", "日赚1o0o", "搞9ooo", "来1o0", "要5o0", "赚o99"}
	for _, s := range hits {
		if ObfuscatedAmount(s) == "" {
			t.Fatalf("%q 应命中", s)
		}
	}
	misses := []string{"1000", "00", "2000", "１０００", "ooo", "hello", "1", "room1000", "", "1ooo", "1OOO", "99oo", "9ooo", "1o0o", "o99", "TTKo1fRX7shQH4P59JKcQQ5RMBJzMV4W7dw"}
	for _, s := range misses {
		if got := ObfuscatedAmount(s); got != "" {
			t.Fatalf("%q 不应命中，得到 %q", s, got)
		}
	}
}

func TestKeywordContains(t *testing.T) {
	if !KeywordContains("YUUU", "yu") || !KeywordContains("廣告群", "广告") {
		t.Fatal("应忽略大小写和简繁")
	}
	if KeywordContains("苹果", "水果") || KeywordContains("  ", "yu") {
		t.Fatal("不含查询词或空查询不应命中")
	}
}

func TestSameKeyword(t *testing.T) {
	if !SameKeyword("VIP", "vip") {
		t.Fatal("VIP 与 vip 应视为同一词")
	}
	if !SameKeyword("广告", "廣告") {
		t.Fatal("广告 与 廣告 应视为同一词")
	}
	if SameKeyword("广告", "微信") {
		t.Fatal("广告 与 微信 不应视为同一词")
	}
}

func TestKeywordFoldCompatibilityIdeograph(t *testing.T) {
	// U+F90A 是兼容汉字 金，NFKC 可折到 金
	if KeywordFold("\uF90A") != KeywordFold("金") {
		t.Fatalf("兼容字未折叠: %q vs %q", KeywordFold("\uF90A"), KeywordFold("金"))
	}
}
