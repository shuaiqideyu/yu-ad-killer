package handlers

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mymmrac/telego"
)

func TestMessageEditInflated(t *testing.T) {
	unit := "这个行情做着难受没思路？顺着趋势做就好了@nxkasdkfgag"
	base := utf8.RuneCountInString(unit)
	cases := []struct {
		name     string
		original int
		edited   int
		want     bool
	}{
		{"空原文", 0, 100, false},
		{"编辑成空", 10, 0, false},
		{"刚好10倍", base, base * 10, false},
		{"超出1个字", base, base*10 + 1, true},
		{"短句11倍", 2, 22, true},
		{"负数", -1, 100, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := messageEditInflated(c.original, c.edited); got != c.want {
				t.Fatalf("messageEditInflated(%d,%d)=%v, 期望 %v", c.original, c.edited, got, c.want)
			}
		})
	}
}

func TestRememberMessageBodyKeepsOriginal(t *testing.T) {
	h := &Handler{}
	chat := telego.Chat{ID: -100, Type: telego.ChatTypeSupergroup}
	key := messageBodyKey{ChatID: chat.ID, MessageID: 9}
	h.rememberMessageBody(&telego.Message{Chat: chat, MessageID: 9, Date: 1_700_000_000, Text: "  你好  "})
	h.rememberMessageBody(&telego.Message{Chat: chat, MessageID: 9, Date: 1_700_000_100, Text: strings.Repeat("你好", 30)})
	h.rememberMessageBody(&telego.Message{Chat: chat, MessageID: 9, Date: 1_700_000_000, EditDate: 1_700_000_200, Text: strings.Repeat("你好", 30)})

	base, ok := h.messageBodies[key]
	if !ok || base.Runes != 2 {
		t.Fatalf("原文长度 = (%d,%v), 期望 (2,true)", base.Runes, ok)
	}
	if h.editGrewPastLimit(&telego.Message{Chat: chat, MessageID: 9, EditDate: 1, Text: strings.Repeat("你好", 10)}) {
		t.Fatal("刚好 10 倍不应踢")
	}
	if !h.editGrewPastLimit(&telego.Message{Chat: chat, MessageID: 9, EditDate: 1, Text: strings.Repeat("你好", 11)}) {
		t.Fatal("11 倍应踢")
	}
	if h.editGrewPastLimit(&telego.Message{Chat: chat, MessageID: 8, EditDate: 1, Text: strings.Repeat("啊", 100)}) {
		t.Fatal("没见过原文不应踢")
	}
	if h.editGrewPastLimit(&telego.Message{Chat: chat, MessageID: 9, EditDate: 1, Text: "   "}) {
		t.Fatal("编辑成空白不应踢")
	}
}

func TestDropOldestMessageBodies(t *testing.T) {
	h := &Handler{messageBodies: map[messageBodyKey]messageBodyBaseline{
		{1, 1}: {Runes: 1, Seen: time.Unix(1, 0)},
		{1, 2}: {Runes: 1, Seen: time.Unix(2, 0)},
		{1, 3}: {Runes: 1, Seen: time.Unix(3, 0)},
	}}
	h.dropOldestMessageBodiesLocked(1)
	if _, ok := h.messageBodies[messageBodyKey{ChatID: 1, MessageID: 1}]; ok {
		t.Fatal("应丢掉最早的一条")
	}
	if len(h.messageBodies) != 2 {
		t.Fatalf("剩下 %d 条, 期望 2", len(h.messageBodies))
	}
}

func TestExpireMessageBodies(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	h := &Handler{messageBodies: map[messageBodyKey]messageBodyBaseline{
		{1, 1}: {Runes: 2, Seen: now.Add(-editBaselineTTL - time.Second)},
		{1, 2}: {Runes: 2, Seen: now.Add(-time.Hour)},
	}}
	h.expireMessageBodiesLocked(now)
	if _, ok := h.messageBodies[messageBodyKey{ChatID: 1, MessageID: 1}]; ok {
		t.Fatal("超过 48 小时的原文应丢掉")
	}
	if _, ok := h.messageBodies[messageBodyKey{ChatID: 1, MessageID: 2}]; !ok {
		t.Fatal("48 小时内的原文应留下")
	}
}
