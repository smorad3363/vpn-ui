package service

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"filippo.io/age"
	"github.com/mhsanaei/3x-ui/v2/logger"
	"github.com/mymmrac/telego"
	tu "github.com/mymmrac/telego/telegoutil"
)

// LegacyRecoveryPreferences is the wire format used by the RC sales routes.
type LegacyRecoveryPreferences struct {
	Recipient string `json:"recipient"`
	ChatId    int64  `json:"chatId"`
	Hours     int    `json:"hours"`
	LimitMiB  int64  `json:"limitMiB"`
}

func LegacyRecoveryBundles() ([]RecoveryStatus, error) {
	all, err := RecoveryBundles()
	if err != nil {
		return nil, err
	}
	var result []RecoveryStatus
	for _, status := range all {
		if !status.ZIP {
			result = append(result, status)
		}
	}
	return result, nil
}

func LegacyRecoveryDownload(id string) (string, error) {
	return recoveryBundleFile(RecoveryStatus{Id: id})
}

func createLegacyRecoveryBundle(settings LegacyRecoveryPreferences) (RecoveryStatus, error) {
	recipient, err := age.ParseX25519Recipient(settings.Recipient)
	if err != nil {
		return RecoveryStatus{}, errors.New("configure the recovery public key")
	}
	return createRecoveryBundle(RecoveryPreferences{Minutes: settings.Hours * 60, LimitMiB: settings.LimitMiB}, recipient)
}

func recoveryStatusDetail(status RecoveryStatus) string {
	pending := 0
	for _, part := range status.Parts {
		if !part.Sent {
			pending++
		}
	}
	return fmt.Sprintf("%s · %d parts pending", status.Id, pending)
}

func LegacyRecoverySettings() (LegacyRecoveryPreferences, error) {
	out := LegacyRecoveryPreferences{Hours: 24, LimitMiB: 4096}
	var settings SettingService
	value, err := settings.getString("portableRecovery")
	if err != nil || value == "" {
		return out, err
	}
	err = json.Unmarshal([]byte(value), &out)
	return out, err
}

func SaveLegacyRecoverySettings(preferences LegacyRecoveryPreferences) error {
	if _, err := age.ParseX25519Recipient(preferences.Recipient); err != nil && preferences.Recipient != "" {
		return errors.New("invalid recovery public key")
	}
	if preferences.Hours < 1 || preferences.Hours > 168 || preferences.LimitMiB < 256 ||
		preferences.LimitMiB > 16384 || preferences.ChatId < 0 {
		return errors.New("invalid recovery schedule, disk limit or destination")
	}
	data, err := json.Marshal(preferences)
	if err != nil {
		return err
	}
	var settings SettingService
	return settings.setString("portableRecovery", string(data))
}

func writeLegacyRecoveryBundle(output io.Writer, recipient age.Recipient, inv recoveryInventory) error {
	encrypted, err := age.Encrypt(output, recipient)
	if err != nil {
		return err
	}
	compressed := gzip.NewWriter(encrypted)
	tw := tar.NewWriter(compressed)
	for i := range inv.manifest.Files {
		file := &inv.manifest.Files[i]
		source, err := os.Open(inv.sources[file.Path])
		if err != nil {
			return err
		}
		hash := sha256.New()
		err = tw.WriteHeader(&tar.Header{Name: file.Name, Typeflag: tar.TypeReg, Mode: 0o600, Size: file.Size})
		if err == nil {
			_, err = io.CopyN(io.MultiWriter(tw, hash), source, file.Size)
		}
		if err == nil {
			var extra [1]byte
			if n, _ := source.Read(extra[:]); n != 0 {
				err = fmt.Errorf("file changed while creating recovery bundle: %q", file.Path)
			}
		}
		source.Close()
		if err != nil {
			return err
		}
		file.SHA256 = hex.EncodeToString(hash.Sum(nil))
	}
	manifest, err := json.Marshal(inv.manifest)
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: "manifest.json", Typeflag: tar.TypeReg, Mode: 0o600, Size: int64(len(manifest))}); err != nil {
		return err
	}
	if _, err := tw.Write(manifest); err != nil {
		return err
	}
	return errors.Join(tw.Close(), compressed.Close(), encrypted.Close())
}

func legacyRecoverySender(chatId int64) (recoverySend, error) {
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
	if err != nil || chat == nil || chat.Type != telego.ChatTypePrivate {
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

func deliverLegacyRecovery(status RecoveryStatus, chat int64, send recoverySend) error {
	file, err := recoveryBundleFile(status)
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

func RunLegacyRecovery(create bool) {
	if !recoveryJobMu.TryLock() {
		return
	}
	defer recoveryJobMu.Unlock()
	settings, err := LegacyRecoverySettings()
	if err != nil {
		_ = SetOperationalAlert("backup/settings", 4, "Recovery settings could not be loaded")
		return
	}
	bundles, err := LegacyRecoveryBundles()
	if err != nil {
		_ = SetOperationalAlert("backup/local", 4, "Recovery inventory could not be read")
		return
	}
	var damaged bool
	if len(bundles) != 0 {
		path, err := recoveryBundleFile(bundles[0])
		if err != nil {
			damaged = true
		} else if info, err := os.Stat(path); err != nil || info.Size() != bundles[0].Size {
			damaged = true
		}
	}
	if settings.Recipient == "" {
		_ = SetOperationalAlert("backup/local", 4, "Recovery public key has not been configured")
	} else if create || damaged || len(bundles) == 0 || time.Since(bundles[0].Created) >= time.Duration(settings.Hours)*time.Hour {
		status, err := createLegacyRecoveryBundle(settings)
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
	send, err := legacyRecoverySender(settings.ChatId)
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
			if err := deliverLegacyRecovery(status, settings.ChatId, send); err != nil {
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

func LegacyRecoveryBotConfigured() bool {
	settings, err := LegacyRecoverySettings()
	return err == nil && settings.ChatId > 0 && (&Tgbot{}).IsRunning()
}
