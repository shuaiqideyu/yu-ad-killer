package handlers

import (
	"log"
	"sort"
	"time"
	"unicode/utf8"

	"telegram-ban-bot/internal/service"
	"telegram-ban-bot/pkg/utils"

	"github.com/mymmrac/telego"
)

const (
	// 编辑后字数必须大于原文的 10 倍。刚好 10 倍不踢。
	editInflationFactor = 10
	// 普通成员只能在发出后 48 小时内编辑。过了这段时间原文长度不再保留。
	editBaselineTTL = 48 * time.Hour
	// 满了丢掉最早看见的。短消息编辑拉长通常很快，留下最近的。
	editBaselineMax = 100_000
)

type messageBodyKey struct {
	ChatID    int64
	MessageID int
}

type messageBodyBaseline struct {
	Runes   int
	Seen    time.Time
	Handled bool
}

// messageEditInflated 编辑后的字数是否超出原文的 10 倍。
// 原文没有字时无法比较。刚好 10 倍不算超出。
func messageEditInflated(originalRunes, editedRunes int) bool {
	if originalRunes <= 0 || editedRunes <= 0 {
		return false
	}
	return editedRunes > originalRunes*editInflationFactor
}

func messageSeenAt(message *telego.Message) time.Time {
	if message != nil && message.Date > 0 {
		return time.Unix(message.Date, 0)
	}
	return time.Now()
}

// rememberMessageBody 记下第一次看见的正文长度。编辑不覆盖原文。
func (h *Handler) rememberMessageBody(message *telego.Message) {
	if h == nil || message == nil || message.EditDate != 0 || message.MessageID == 0 {
		return
	}
	n := utf8.RuneCountInString(h.extractMessageText(message))
	if n <= 0 {
		return
	}
	key := messageBodyKey{ChatID: message.Chat.ID, MessageID: message.MessageID}
	now := time.Now()

	h.messageBodyMu.Lock()
	defer h.messageBodyMu.Unlock()
	if h.messageBodies == nil {
		h.messageBodies = make(map[messageBodyKey]messageBodyBaseline)
	}
	if _, ok := h.messageBodies[key]; ok {
		return
	}
	if len(h.messageBodies) >= editBaselineMax {
		h.expireMessageBodiesLocked(now)
	}
	if len(h.messageBodies) >= editBaselineMax {
		h.dropOldestMessageBodiesLocked(len(h.messageBodies) - editBaselineMax + 1)
	}
	if len(h.messageBodies) >= editBaselineMax {
		return
	}
	h.messageBodies[key] = messageBodyBaseline{
		Runes: n,
		Seen:  messageSeenAt(message),
	}
}

// editGrewPastLimit 这条编辑的正文是否已经超出记下的原文 10 倍。
func (h *Handler) editGrewPastLimit(message *telego.Message) bool {
	if h == nil || message == nil || message.EditDate == 0 || message.MessageID == 0 {
		return false
	}
	edited := utf8.RuneCountInString(h.extractMessageText(message))
	key := messageBodyKey{ChatID: message.Chat.ID, MessageID: message.MessageID}

	h.messageBodyMu.Lock()
	defer h.messageBodyMu.Unlock()
	base, ok := h.messageBodies[key]
	if !ok {
		return false
	}
	return messageEditInflated(base.Runes, edited)
}

// kickIfInflatedEdit 编辑后超出原文 10 倍：踢出并清掉他在这个群的全部消息，不写拉黑记录。
// 返回 true 时调用方不再继续检测，避免同一条又被拉黑。
func (h *Handler) kickIfInflatedEdit(message *telego.Message) bool {
	if h == nil || message == nil || message.From == nil || message.EditDate == 0 || message.MessageID == 0 {
		return false
	}
	edited := utf8.RuneCountInString(h.extractMessageText(message))
	key := messageBodyKey{ChatID: message.Chat.ID, MessageID: message.MessageID}

	h.messageBodyMu.Lock()
	base, ok := h.messageBodies[key]
	if !ok || !messageEditInflated(base.Runes, edited) {
		h.messageBodyMu.Unlock()
		return false
	}
	if base.Handled {
		h.messageBodyMu.Unlock()
		return true
	}
	original := base.Runes
	base.Handled = true
	h.messageBodies[key] = base
	h.messageBodyMu.Unlock()

	chatID := message.Chat.ID
	userID := message.From.ID
	if h.isUserChatAdminViaAPI(chatID, userID) {
		if h.cache != nil {
			h.cache.AddChatAdmin(chatID, userID)
		}
		log.Printf("[编辑拉长] 单点复核命中管理员,跳过 chat=%d user=%d", chatID, userID)
		return true
	}

	kicked := true
	if err := h.kickUserFromChat(chatID, userID, "编辑拉长", true); err != nil {
		kicked = false
		if isUserAdminAPIError(err) {
			if h.cache != nil {
				h.cache.AddChatAdmin(chatID, userID)
			}
			log.Printf("[编辑拉长] 踢出时识别为群管理员,加入缓存 chat=%d user=%d", chatID, userID)
			return true
		}
		log.Printf("[编辑拉长] 踢出失败 chat=%d user=%d err=%v", chatID, userID, err)
	}

	if h.banService != nil {
		if err := h.banService.DeleteMessage(chatID, message.MessageID); err != nil {
			log.Printf("[编辑拉长] 删除消息失败 chat=%d message=%d user=%d err=%v",
				chatID, message.MessageID, userID, err)
		}
	}
	if !kicked {
		return true
	}

	log.Printf("[编辑拉长] 已踢出并清除本群全部消息 chat=%d user=%d message=%d 原文=%d字 编辑后=%d字",
		chatID, userID, message.MessageID, original, edited)
	if h.broadcastSvc != nil {
		h.broadcastSvc.SendBanAsync(service.BanBroadcast{
			Chat:        &message.Chat,
			UserID:      userID,
			UserName:    utils.GetFullName(message.From.FirstName, message.From.LastName),
			Username:    message.From.Username,
			Action:      "踢出",
			Duration:    "踢出",
			Reason:      "编辑后正文超过原文10倍",
			MessageText: h.extractMessageText(message),
			OperatorID:  0,
		})
	}
	return true
}

func (h *Handler) cleanMessageBodies() {
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			h.messageBodyMu.Lock()
			h.expireMessageBodiesLocked(time.Now())
			h.messageBodyMu.Unlock()
		case <-h.stopCh:
			return
		}
	}
}

func (h *Handler) expireMessageBodiesLocked(now time.Time) {
	if h == nil || len(h.messageBodies) == 0 {
		return
	}
	cutoff := now.Add(-editBaselineTTL)
	for key, base := range h.messageBodies {
		if !base.Seen.After(cutoff) {
			delete(h.messageBodies, key)
		}
	}
}

func (h *Handler) dropOldestMessageBodiesLocked(n int) {
	if h == nil || n <= 0 || len(h.messageBodies) == 0 {
		return
	}
	type aged struct {
		key  messageBodyKey
		seen time.Time
	}
	items := make([]aged, 0, len(h.messageBodies))
	for key, base := range h.messageBodies {
		items = append(items, aged{key: key, seen: base.Seen})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].seen.Before(items[j].seen) })
	if n > len(items) {
		n = len(items)
	}
	for i := 0; i < n; i++ {
		delete(h.messageBodies, items[i].key)
	}
}
