package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v2/logger"
	"github.com/mymmrac/telego"
	tu "github.com/mymmrac/telego/telegoutil"
)

type recoveryNamedReader struct {
	io.Reader
	name string
}

func (r recoveryNamedReader) Name() string { return r.name }

type recoverySend func(recoveryNamedReader) error

var recoveryJobMu sync.Mutex

func privateRecoverySender(chatId int64) (recoverySend, error) {
	tgBotMutex.Lock()
	client := bot
	active := isRunning
	tgBotMutex.Unlock()
	if !active || client == nil || chatId <= 0 {
		return nil, errors.New("configure the Telegram bot and private backup chat")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	chat, err := client.GetChat(ctx, &telego.GetChatParams{ChatID: tu.ID(chatId)})
	if err != nil || chat.Type != telego.ChatTypePrivate {
		return nil, errors.New("Telegram backup chat cannot be verified as private")
	}
	return func(reader recoveryNamedReader) error {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		_, err := client.SendDocument(ctx, tu.Document(tu.ID(chatId), tu.File(reader)))
		if err != nil {
			return errors.New("Telegram rejected the archive upload")
		}
		return nil
	}, nil
}

func deliverRecovery(status RecoveryStatus, chat int64, send recoverySend) error {
	file, err := recoveryBundleFile(status.Id)
	if err != nil {
		return err
	}
	dir := filepath.Dir(file)
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	if status.ChatId != chat {
		for i := range status.Parts {
			status.Parts[i].Sent = false
		}
		status.ManifestSent, status.Delivered, status.ChatId = false, time.Time{}, chat
	}
	offset := int64(0)
	for i := range status.Parts {
		part := &status.Parts[i]
		start := offset
		offset += part.Size
		if part.Sent {
			continue
		}
		hash := sha256.New()
		n, err := io.Copy(hash, io.NewSectionReader(f, start, part.Size))
		if err != nil || n != part.Size || hex.EncodeToString(hash.Sum(nil)) != part.SHA256 {
			return errors.New("local recovery part failed checksum verification")
		}
		reader := recoveryNamedReader{Reader: io.NewSectionReader(f, start, part.Size), name: part.Name}
		if err := send(reader); err != nil {
			return err
		}
		part.Sent = true
		if err := writeRecoveryStatus(dir, status); err != nil {
			return err
		}
	}
	if !status.ManifestSent {
		message := status
		message.ChatId = 0
		data, err := json.Marshal(message)
		if err != nil {
			return err
		}
		if err := send(recoveryNamedReader{Reader: bytes.NewReader(data), name: status.Id + ".parts.json"}); err != nil {
			return err
		}
		status.ManifestSent = true
	}
	status.Delivered = time.Now().UTC()
	return writeRecoveryStatus(dir, status)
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

func RunPortableRecovery(create bool) {
	if !recoveryJobMu.TryLock() {
		return
	}
	defer recoveryJobMu.Unlock()
	settings, err := RecoverySettings()
	if err != nil {
		_ = SetOperationalAlert("backup/settings", 4, "Recovery settings could not be loaded")
		return
	}
	bundles, err := RecoveryBundles()
	if err != nil {
		_ = SetOperationalAlert("backup/local", 4, "Recovery inventory could not be read")
		return
	}
	var damaged bool
	if len(bundles) != 0 {
		path, err := recoveryBundleFile(bundles[0].Id)
		if err != nil {
			damaged = true
		} else if info, err := os.Stat(path); err != nil || info.Size() != bundles[0].Size {
			damaged = true
		}
	}
	if settings.Recipient == "" {
		_ = SetOperationalAlert("backup/local", 4, "Recovery public key has not been configured")
	} else if create || damaged || len(bundles) == 0 || time.Since(bundles[0].Created) >= time.Duration(settings.Hours)*time.Hour {
		status, err := CreateRecoveryBundle(settings)
		if err != nil {
			_ = SetOperationalAlert("backup/local", 4, err.Error())
		} else {
			_ = SetOperationalAlert("backup/local", 0, "")
			bundles = append([]RecoveryStatus{status}, bundles...)
		}
	} else {
		_ = SetOperationalAlert("backup/local", 0, "")
	}
	if count := logger.DroppedRequestArchives(); count != 0 {
		_ = SetOperationalAlert("logs/space", 3, "The log disk budget has been reached")
	}
	send, err := privateRecoverySender(settings.ChatId)
	if err != nil {
		_ = SetOperationalAlert("backup/telegram", 4, err.Error())
		return
	}
	// The newest copy and any interrupted uploads have priority over log archives.
	for i, status := range bundles {
		if i > 0 && !status.Delivered.IsZero() {
			continue
		}
		if status.Delivered.IsZero() || status.ChatId != settings.ChatId {
			if err := deliverRecovery(status, settings.ChatId, send); err != nil {
				_ = SetOperationalAlert("backup/telegram", 4, recoveryStatusDetail(status)+": "+err.Error())
				return
			}
		}
	}
	_ = SetOperationalAlert("backup/telegram", 0, "")
	if err := deliverRequestArchives(send); err != nil {
		_ = SetOperationalAlert("logs/telegram", 2, "Request archive upload is pending")
	} else {
		_ = SetOperationalAlert("logs/telegram", 0, "")
	}
}

// Publish missing recovery settings without a network call at startup.
func RefreshRecoverySetupAlerts() {
	settings, err := RecoverySettings()
	if err != nil || settings.Recipient == "" {
		_ = SetOperationalAlert("backup/local", 4, "Recovery public key has not been configured")
	}
	if err != nil || settings.ChatId <= 0 {
		_ = SetOperationalAlert("backup/telegram", 4, "Configure the Telegram bot and private backup chat")
	}
}

func RecoveryBotConfigured() bool {
	settings, err := RecoverySettings()
	return err == nil && settings.ChatId > 0 && (&Tgbot{}).IsRunning()
}
