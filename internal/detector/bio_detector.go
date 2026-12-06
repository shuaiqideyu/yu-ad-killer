package detector

import (
	"context"
	"log"
	"strings"
	"telegram-ban-bot/internal/cache"
	"telegram-ban-bot/internal/database/models"
	"telegram-ban-bot/internal/database/repository"
	"telegram-ban-bot/pkg/utils"

	"github.com/mymmrac/telego"
)

// BioDetector 简介检测器
type BioDetector struct {
	cache   *cache.CacheService
	bioRepo *repository.BioRepository
	bot     *telego.Bot
	invites *InviteResolver
}

func NewBioDetector(cache *cache.CacheService, bioRepo *repository.BioRepository, bot *telego.Bot) *BioDetector {
	return &BioDetector{
		cache:   cache,
		bioRepo: bioRepo,
		bot:     bot,
		invites: sharedInviteResolver,
	}
}

func (d *BioDetector) Check(message *telego.Message) (bool, string, string, error) {
	return d.check(message, false)
}

// CheckFresh 强制刷新简介后再检测(用于进群)
func (d *BioDetector) CheckFresh(message *telego.Message) (bool, string, string, error) {
	return d.check(message, true)
}

func (d *BioDetector) check(message *telego.Message, forceRefresh bool) (bool, string, string, error) {
	if message.From == nil {
		return false, "", "", nil
	}

	userID := message.From.ID

	profileText, groupTitle, synced, err := d.getProfileTexts(userID, forceRefresh)
	if err != nil {
		log.Printf("[BioDetector] 获取简介失败: ID=%d Err=%v", userID, err)
		return false, "", "", nil
	}

	if !synced {
		if _, err := d.bioRepo.AddHistoryIfChanged(userID, profileText); err != nil {
			log.Printf("[BioDetector] 更新简介失败: ID=%d, Err=%v", userID, err)
		} else if d.cache != nil {
			d.cache.MarkBioSynced(userID)
		}
	}

	if matched, keyword := matchBioText(profileText, nil); matched {
		log.Printf("[BioDetector] 匹配: ID=%d | 关键词=%s", userID, keyword)
		return true, "bio", keyword, nil
	}
	if d.cache != nil {
		if matched, keyword := d.cache.MatchKeyword("bio", profileText); matched {
			log.Printf("[BioDetector] 匹配: ID=%d | 关键词=%s", userID, keyword)
			return true, "bio", keyword, nil
		}
		if groupTitle != "" {
			if matched, keyword := d.cache.MatchKeyword(string(models.KeywordTypeInvite), groupTitle); matched {
				log.Printf("[BioDetector] 资料群名匹配: ID=%d | 关键词=%s", userID, keyword)
				return true, string(models.BanTypeInvite), keyword, nil
			}
		}
	}
	// 简介里的广告链接是二次跳转：打开链接，用群名对 /q。
	if matched, keyword := matchInviteKeyword(d.cache, d.invites, profileText); matched {
		log.Printf("[BioDetector] 简介邀请链接群名匹配: ID=%d | 关键词=%s", userID, keyword)
		return true, string(models.BanTypeInvite), keyword, nil
	}
	return false, "", "", nil
}

func matchBioText(bio string, keywords []string) (bool, string) {
	switch utils.RussianHit(bio) {
	case "cyrillic":
		return true, "简介含俄语"
	case "place":
		return true, "简介含俄罗斯地区"
	}
	return utils.MatchKeyword(bio, keywords)
}

const profileTitleSep = "\n\x1e"

func packProfile(text, groupTitle string) string {
	if groupTitle == "" {
		return text
	}
	return text + profileTitleSep + groupTitle
}

func unpackProfile(cached string) (text, groupTitle string) {
	text, groupTitle, ok := strings.Cut(cached, profileTitleSep)
	if !ok {
		return cached, ""
	}
	return text, groupTitle
}

func (d *BioDetector) getProfileTexts(userID int64, forceRefresh bool) (text string, groupTitle string, synced bool, err error) {
	if !forceRefresh {
		if cached, ok, alreadySynced := d.cache.GetCachedBio(userID); ok {
			text, groupTitle = unpackProfile(cached)
			return text, groupTitle, alreadySynced, nil
		}
	} else {
		d.cache.InvalidateCachedBio(userID)
	}

	chat, err := d.bot.GetChat(context.Background(), &telego.GetChatParams{
		ChatID: telego.ChatID{ID: userID},
	})
	if err != nil {
		return "", "", false, err
	}

	text, groupTitle = profileParts(chat)
	d.cache.SetCachedBio(userID, packProfile(text, groupTitle))
	return text, groupTitle, false, nil
}

func profileParts(chat *telego.ChatFullInfo) (text, groupTitle string) {
	if chat == nil {
		return "", ""
	}
	var parts []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" {
			parts = append(parts, s)
		}
	}
	add(chat.Bio)
	if chat.BusinessIntro != nil {
		add(chat.BusinessIntro.Title)
		add(chat.BusinessIntro.Message)
	}
	if chat.BusinessLocation != nil {
		add(chat.BusinessLocation.Address)
	}
	if chat.PersonalChat != nil {
		groupTitle = strings.TrimSpace(chat.PersonalChat.Title)
		add(chat.PersonalChat.Username)
	}
	return strings.Join(parts, "\n"), groupTitle
}
