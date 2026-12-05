package service

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
)

type ConfigExport struct {
	Name    string
	Content string
}

// RenderSalesConfig is registered by the executable, which owns both the panel
// and subscription server. This keeps both surfaces on the same renderer.
var RenderSalesConfig func(subId, host string) ([]ConfigExport, error)

func (SalesService) ConfigFiles(actor *model.User, id int, host string) ([]ConfigExport, error) {
	if actor == nil || RenderSalesConfig == nil {
		return nil, ErrSalesScope
	}
	tx := database.GetDB()
	var sold model.SoldService
	if err := tx.Where("account_id = ? AND provisioning = ? AND delete_pending = ?", id, false, false).Take(&sold).Error; err != nil {
		return nil, ErrSalesScope
	}
	if !actor.IsSuperAdmin && sold.UserId != actor.Id {
		return nil, ErrSalesScope
	}
	var account model.Account
	if err := tx.Take(&account, id).Error; err != nil {
		return nil, err
	}
	if !account.Enable || account.SubID == "" || account.ExpiryTime > 0 && account.ExpiryTime <= time.Now().UnixMilli() {
		return nil, errors.New("service is not active")
	}
	files, err := RenderSalesConfig(account.SubID, host)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, errors.New("no usable configuration is available")
	}
	return files, nil
}

func (sales SalesService) ConfigArchive(actor *model.User, id int, host string) ([]byte, error) {
	files, err := sales.ConfigFiles(actor, id, host)
	if err != nil {
		return nil, err
	}
	var output bytes.Buffer
	archive := zip.NewWriter(&output)
	for i, entry := range files {
		base := filepath.Base(entry.Name)
		if base == "." || strings.ContainsAny(base, "/\\\x00\r\n") {
			return nil, errors.New("invalid configuration filename")
		}
		part, err := archive.Create(fmt.Sprintf("%02d-%s", i+1, base))
		if err != nil {
			return nil, err
		}
		if _, err := part.Write([]byte(entry.Content)); err != nil {
			return nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}
