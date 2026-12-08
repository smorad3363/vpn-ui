package controller

import (
	"net/http"
	"os"
	"path/filepath"

	"github.com/gin-gonic/gin"
	"github.com/mhsanaei/3x-ui/v2/web/service"
)

func (a *SettingController) recoveryStatus(c *gin.Context) {
	settings, err := service.RecoverySettings()
	if err != nil {
		jsonMsg(c, "", err)
		return
	}
	notifications, authorized, err := service.TelegramBackupStatus()
	if err != nil {
		jsonMsg(c, "", err)
		return
	}
	bundles, err := service.RecoveryBundles()
	c.Header("Cache-Control", "no-store")
	jsonObj(c, gin.H{"settings": settings, "bundles": bundles, "notifications": notifications, "authorized": authorized, "restore": service.GetRecoveryUploadStatus()}, err)
}

func (a *SettingController) recoveryTelegramSettings(c *gin.Context) {
	var form service.TelegramBackupSetup
	if err := c.ShouldBind(&form); err != nil {
		jsonMsg(c, "", err)
		return
	}
	jsonMsg(c, "", service.SaveTelegramBackupSetup(form))
}

func (a *SettingController) recoverySettings(c *gin.Context) {
	var form service.RecoveryPreferences
	if err := c.ShouldBind(&form); err != nil {
		jsonMsg(c, "", err)
		return
	}
	err := service.SaveRecoverySettings(form)
	if err == nil {
		service.QueuePortableRecovery(false)
	}
	jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifySettings"), err)
}

func (a *SettingController) recoveryRun(c *gin.Context) {
	var form struct {
		Create bool `json:"create" form:"create"`
	}
	if err := c.ShouldBind(&form); err != nil {
		jsonMsg(c, "", err)
		return
	}
	service.QueuePortableRecovery(form.Create)
	jsonMsg(c, "", nil)
}

func (a *SettingController) recoveryDownload(c *gin.Context) {
	path, err := service.RecoveryDownload(c.Param("id"))
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		c.Status(http.StatusNotFound)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.FileAttachment(path, filepath.Base(path))
}

func (a *SettingController) recoveryUpload(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.RecoveryUploadLimit)
	reader, err := c.Request.MultipartReader()
	if err == nil {
		err = service.QueueRecoveryUpload(reader)
	}
	jsonMsg(c, "", err)
}
