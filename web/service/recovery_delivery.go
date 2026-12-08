package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/logger"
	"github.com/mymmrac/telego"
	tu "github.com/mymmrac/telego/telegoutil"
	"gorm.io/gorm"
)

type recoveryNamedReader struct {
	io.Reader
	name    string
	caption string
}

func (r recoveryNamedReader) Name() string { return r.name }

type recoverySend func(recoveryNamedReader) error

type recoveryTelegramConfig struct {
	enabled   bool
	token     string
	chatIDs   string
	proxy     string
	apiServer string
	sendLogs  bool
}

func loadRecoveryTelegramConfig(db *gorm.DB) (recoveryTelegramConfig, error) {
	keys := []string{"tgBotEnable", "tgBotToken", "tgBotChatId", "tgBotProxy", "tgBotAPIServer"}
	var rows []model.Setting
	if err := db.Where("key IN ?", keys).Find(&rows).Error; err != nil {
		return recoveryTelegramConfig{}, err
	}
	values := make(map[string]string, len(rows))
	for _, row := range rows {
		values[row.Key] = strings.TrimSpace(row.Value)
	}
	return recoveryTelegramConfig{
		enabled: values["tgBotEnable"] == "true", token: values["tgBotToken"], chatIDs: values["tgBotChatId"],
		proxy: values["tgBotProxy"], apiServer: values["tgBotAPIServer"],
	}, nil
}

func (c recoveryTelegramConfig) privateChatIDs() []int64 {
	var chats []int64
	for value := range strings.SplitSeq(c.chatIDs, ",") {
		chat, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err == nil && chat > 0 && !slices.Contains(chats, chat) {
			chats = append(chats, chat)
		}
	}
	return chats
}

var (
	recoveryWake   = make(chan struct{}, 1)
	recoveryCreate atomic.Bool
	recoveryJobMu  sync.Mutex
)

// QueuePortableRecovery combines pending requests without blocking the settings save.
func QueuePortableRecovery(create bool) {
	if create {
		recoveryCreate.Store(true)
	}
	select {
	case recoveryWake <- struct{}{}:
	default:
	}
}

func RunRecoveryScheduler(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	QueuePortableRecovery(false)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-recoveryWake:
		}
		if ctx.Err() == nil {
			runPortableRecovery(ctx, recoveryCreate.Swap(false))
		}
	}
}

func privateRecoverySender(parent context.Context, client *telego.Bot, chatID int64) (recoverySend, error) {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	chat, err := client.GetChat(ctx, &telego.GetChatParams{ChatID: tu.ID(chatID)})
	if err != nil || chat == nil || chat.Type != telego.ChatTypePrivate {
		return nil, errors.New("open a private chat with the Telegram bot and check the admin chat ID")
	}
	return func(reader recoveryNamedReader) error {
		ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
		defer cancel()
		if _, err := client.SendDocument(ctx, tu.Document(tu.ID(chatID), tu.File(reader)).WithCaption(reader.caption)); err != nil {
			return errors.New("Telegram backup upload is pending")
		}
		return nil
	}, nil
}

func deliverRecovery(status *RecoveryStatus, chat int64, send recoverySend) error {
	return deliverRecoveryGrouped(status, chat, send, nil)
}

func deliverRecoveryGrouped(status *RecoveryStatus, chat int64, send recoverySend, group func([]recoveryNamedReader) error) error {
	file, err := recoveryBundleFile(*status)
	if err != nil {
		return err
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	dir := filepath.Dir(file)
	if status.Deliveries == nil {
		status.Deliveries = make(map[int64]RecoveryDelivery)
	}
	progress := status.Deliveries[chat]
	if !progress.Delivered.IsZero() {
		return nil
	}
	if len(status.Parts) == 0 || progress.PartsSent < 0 || progress.PartsSent > len(status.Parts) {
		return errors.New("invalid backup upload state")
	}
	if progress.Individual {
		group = nil
	}
	single := len(status.Parts) == 1
	var batch []recoveryNamedReader
	var offset int64
	for i, part := range status.Parts {
		start := offset
		offset += part.Size
		if i < progress.PartsSent {
			continue
		}
		digest := sha256.New()
		n, err := io.Copy(digest, io.NewSectionReader(f, start, part.Size))
		if err != nil || n != part.Size || hex.EncodeToString(digest.Sum(nil)) != part.SHA256 {
			return errors.New("local backup part failed checksum verification")
		}
		name := part.Name
		if single {
			name = status.archiveName()
		}
		caption := ""
		if single && status.DisplayName != "" {
			name = status.DisplayName + ".zip"
			caption = "✅ بکاپ کامل | " + status.DisplayName
		}
		reader := recoveryNamedReader{Reader: io.NewSectionReader(f, start, part.Size), name: name, caption: caption}
		batch = append(batch, reader)
		if group != nil && !single && len(batch) < 5 && i+1 < len(status.Parts) {
			continue
		}
		if group != nil && len(batch) > 1 {
			if err := group(batch); err != nil {
				progress.Individual = true
				status.Deliveries[chat] = progress
				return errors.Join(err, writeRecoveryStatus(dir, *status))
			}
		} else if err := send(reader); err != nil {
			return err
		}
		batch = nil
		progress.PartsSent = i + 1
		if single {
			progress.Delivered = time.Now().UTC()
		}
		status.Deliveries[chat] = progress
		if err := writeRecoveryStatus(dir, *status); err != nil {
			return err
		}
	}
	if single {
		return nil
	}
	manifest := *status
	manifest.Deliveries = nil
	manifest.LogArchives = nil
	data, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	name := status.Id
	if status.DisplayName != "" {
		name = status.DisplayName
	}
	if err := send(recoveryNamedReader{Reader: bytes.NewReader(data), name: name + ".parts.json", caption: fmt.Sprintf("✅ ارسال هر %d قسمت کامل شد. این فایل را کنار قسمت‌ها نگه دارید.", len(status.Parts))}); err != nil {
		return err
	}
	progress.Delivered = time.Now().UTC()
	status.Deliveries[chat] = progress
	return writeRecoveryStatus(dir, *status)
}

func deliverRequestArchives(send recoverySend) error {
	paths, err := logger.RequestArchives()
	if err != nil {
		return err
	}
	sent := 0
	for _, path := range paths {
		if sent >= 20 {
			break
		}
		if strings.HasSuffix(path, ".sent.zip") {
			continue
		}
		f, err := os.Open(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		err = send(recoveryNamedReader{Reader: f, name: filepath.Base(path)})
		f.Close()
		if err != nil {
			return err
		}
		sent++
		if err := logger.MarkRequestArchiveSent(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func recoveryDue(bundles []RecoveryStatus, minutes int, now time.Time) bool {
	if len(bundles) == 0 || !bundles[0].ZIP {
		return true
	}
	status := bundles[0]
	path, err := recoveryBundleFile(status)
	if err != nil {
		return true
	}
	info, err := os.Stat(path)
	return err != nil || info.Size() != status.Size ||
		!now.Before(status.Created.Add(time.Duration(minutes)*time.Minute))
}

func pendingRecovery(status RecoveryStatus, chat int64, latest bool) bool {
	return status.ZIP && status.Deliveries[chat].Delivered.IsZero() && (latest || status.Delivered.IsZero())
}

func updateRecoveryDelivered(status *RecoveryStatus, chats []int64) error {
	if !status.ZIP || !status.Delivered.IsZero() || len(chats) == 0 {
		return nil
	}
	for _, chat := range chats {
		if status.Deliveries[chat].Delivered.IsZero() {
			return nil
		}
	}
	dir, err := recoveryDirectory(status.Id)
	if err != nil {
		return err
	}
	for _, p := range status.LogArchives {
		if err := logger.MarkBackupLogSent(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if status.LastEvent > 0 {
		prefs, err := RecoverySettings()
		if err != nil {
			return err
		}
		if prefs.LogDays > 0 {
			cutoff := time.Now().Add(-time.Duration(prefs.LogDays) * 24 * time.Hour).UnixMilli()
			err = database.GetDB().Where("id <= ? AND at < ? AND (action <> ? OR account_id NOT IN (SELECT account_id FROM sold_services))", status.LastEvent, cutoff, "reserve").Delete(&model.PanelEvent{}).Error
			if err != nil {
				return err
			}
		}
	}
	status.Delivered = time.Now().UTC()
	return writeRecoveryStatus(dir, *status)
}

func runPortableRecovery(ctx context.Context, create bool) {
	recoveryJobMu.Lock()
	defer recoveryJobMu.Unlock()
	if ctx.Err() != nil {
		return
	}
	settings, err := RecoverySettings()
	if err != nil {
		_ = SetOperationalAlert("backup/settings", 4, "Backup settings could not be loaded")
		return
	}
	_ = SetOperationalAlert("backup/settings", 0, "")
	telegram, err := loadRecoveryTelegramConfig(database.GetDB())
	if err != nil {
		_ = SetOperationalAlert("backup/telegram", 4, "Telegram settings could not be loaded")
		return
	}
	approved, err := loadZIPTelegramSettings()
	if err != nil {
		_ = SetOperationalAlert("backup/telegram", 4, "Telegram backup settings could not be loaded")
		return
	}
	telegram.sendLogs = approved.RequestLogs
	chats := telegram.privateChatIDs()
	configured := telegram.enabled && telegram.token != "" && len(chats) != 0 && telegram.destination() == approved.Destination
	bundles, err := RecoveryBundles()
	if err != nil {
		_ = SetOperationalAlert("backup/local", 4, "Backup inventory could not be read")
		return
	}
	if err := logger.MaintainRecoveryLogs(settings.LogDays); err != nil {
		_ = SetOperationalAlert("logs/space", 3, err.Error())
	}
	var retained []RecoveryStatus
	for _, bundle := range bundles {
		if bundle.ZIP && !bundle.Delivered.IsZero() && time.Since(bundle.Delivered) >= 24*time.Hour {
			path, e := recoveryDirectory(bundle.Id)
			if e == nil && os.RemoveAll(path) == nil {
				continue
			}
		}
		retained = append(retained, bundle)
	}
	bundles = retained
	bundles = slices.DeleteFunc(bundles, func(bundle RecoveryStatus) bool { return !bundle.ZIP })
	if create || (configured && recoveryDue(bundles, settings.Minutes, time.Now())) {
		if _, err := CreateRecoveryBundle(settings); err != nil {
			_ = SetOperationalAlert("backup/local", 4, err.Error())
		} else {
			_ = SetOperationalAlert("backup/local", 0, "")
			bundles, err = RecoveryBundles()
			if err != nil {
				_ = SetOperationalAlert("backup/local", 4, "Backup inventory could not be read")
				return
			}
			bundles = slices.DeleteFunc(bundles, func(bundle RecoveryStatus) bool { return !bundle.ZIP })
		}
	}
	if !configured {
		_ = SetOperationalAlert("backup/telegram", 4, "Save the active bot token and private admin chat ID under Telegram Bot settings")
		return
	}
	sendRecoveryAndLogs(ctx, telegram, chats, bundles)
}

func sendRecoveryAndLogs(ctx context.Context, telegram recoveryTelegramConfig, chats []int64, bundles []RecoveryStatus) {
	var uploadErr error
	defer func() {
		for i := range bundles {
			if err := updateRecoveryDelivered(&bundles[i], chats); err != nil {
				uploadErr = err
			}
		}
		if uploadErr != nil {
			_ = SetOperationalAlert("backup/telegram", 4, uploadErr.Error())
		} else {
			_ = SetOperationalAlert("backup/telegram", 0, "")
		}
	}()
	var pending []int64
	for _, chat := range chats {
		for i, status := range bundles {
			if pendingRecovery(status, chat, i == 0) {
				pending = append(pending, chat)
				break
			}
		}
	}
	if len(pending) == 0 {
		_ = SetOperationalAlert("logs/telegram", 0, "")
		return
	}
	client, err := (&Tgbot{}).NewBot(telegram.token, telegram.proxy, telegram.apiServer)
	if err != nil {
		uploadErr = errors.New("the Telegram bot could not be initialized")
		return
	}
	for _, chat := range pending {
		send, err := privateRecoverySender(ctx, client, chat)
		if err != nil {
			uploadErr = err
			continue
		}
		for i := range bundles {
			if !pendingRecovery(bundles[i], chat, i == 0) {
				continue
			}
			group := func(readers []recoveryNamedReader) error {
				media := make([]telego.InputMedia, 0, len(readers))
				for _, r := range readers {
					media = append(media, tu.MediaDocument(tu.File(r)))
				}
				upload, cancel := context.WithTimeout(ctx, 10*time.Minute)
				defer cancel()
				_, err := client.SendMediaGroup(upload, &telego.SendMediaGroupParams{ChatID: tu.ID(chat), Media: media})
				if err != nil {
					return errors.New("Telegram backup group upload is pending")
				}
				return nil
			}
			if err := deliverRecoveryGrouped(&bundles[i], chat, send, group); err != nil {
				uploadErr = err
				break
			}
		}
	}
}
