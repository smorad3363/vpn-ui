package service

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/mhsanaei/3x-ui/v2/config"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var deliveryMu sync.Mutex
var deliveryTokenFormat = regexp.MustCompile(`^[0-9]{5,16}:[A-Za-z0-9_-]{20,128}$`)
var deliveryTokenInText = regexp.MustCompile(`\d{5,16}:[A-Za-z0-9_-]{20,128}`)
var deliveryComment = regexp.MustCompile(`^New account created by ([0-9]{1,16}) at ([0-9]{2}-[0-9]{2}-[0-9]{4} [0-9]{2}:[0-9]{2}:[0-9]{2})$`)
var deliveryHostFormat = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
var deliveryHTTP = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

const deliveryMaxAttempts = 3
const deliveryMaxAge = 10 * time.Minute

// The key is outside the database and excluded from portable recovery archives.
// Copy it separately via a trusted root-only channel before restoring, or
// delete and re-enrol bot records. Never silently generate a replacement key.
func deliveryKey(create bool) ([]byte, error) {
	path := filepath.Join(config.GetDBFolderPath(), ".sales-bot.key")
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) && create {
		var n int64
		if err := database.GetDB().Model(&model.DeliveryBot{}).Count(&n).Error; err != nil || n != 0 {
			return nil, errors.New("sales bot encryption key unavailable")
		}
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil { return nil, errors.New("key generation failed") }
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil { return nil, errors.New("key storage failed") }
		_, writeErr := f.Write(key)
		syncErr := f.Sync()
		closeErr := f.Close()
		if writeErr != nil || syncErr != nil || closeErr != nil {
			return nil, errors.New("key storage failed")
		}
		return key, nil
	}
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() != 32 {
		return nil, errors.New("sales bot encryption key unavailable")
	}
	key, err := os.ReadFile(path)
	if err != nil || len(key) != 32 { return nil, errors.New("sales bot encryption key unavailable") }
	return key, nil
}

func deliveryCipher(key []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(key)
	if err != nil { return nil, err }
	return cipher.NewGCM(b)
}

func sealDeliveryToken(key []byte, id int64, token string) ([]byte, error) {
	a, err := deliveryCipher(key)
	if err != nil { return nil, err }
	nonce := make([]byte, a.NonceSize())
	if _, err = rand.Read(nonce); err != nil { return nil, err }
	return a.Seal(nonce, nonce, []byte(token), []byte(strconv.FormatInt(id,10))), nil
}

func openDeliveryToken(key []byte, id int64, data []byte) (string, error) {
	a, err := deliveryCipher(key)
	if err != nil { return "", err }
	if len(data) < a.NonceSize()+a.Overhead() { return "", errors.New("invalid encrypted token") }
	plain, err := a.Open(nil, data[:a.NonceSize()], data[a.NonceSize():], []byte(strconv.FormatInt(id,10)))
	if err != nil { return "", errors.New("invalid encrypted token") }
	defer clear(plain)
	if !deliveryTokenFormat.Match(plain) { return "", errors.New("invalid encrypted token") }
	return string(plain), nil
}

type deliveryTelegramResult struct {
	OK bool `json:"ok"`
	ErrorCode int `json:"error_code"`
	Parameters struct { RetryAfter int `json:"retry_after"` } `json:"parameters"`
	Result json.RawMessage `json:"result"`
}

// Do not propagate errors containing the request URL (the URL contains the token).
// Fixed HTTPS origin, no redirects and bounded response.
func deliveryTelegram(ctx context.Context, client *http.Client, token, method, contentType string, body io.Reader) (deliveryTelegramResult, int, error) {
	var result deliveryTelegramResult
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.telegram.org/bot"+token+"/"+method, body)
	if err != nil { return result, 0, errors.New("Telegram request failed") }
	if contentType != "" { req.Header.Set("Content-Type", contentType) }
	res, err := client.Do(req)
	if err != nil { return result, 0, errors.New("Telegram network outcome unknown") }
	defer res.Body.Close()
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&result); err != nil {
		return result, res.StatusCode, errors.New("Telegram response outcome unknown")
	}
	return result, res.StatusCode, nil
}

func AddDeliveryBot(ctx context.Context, token, description string) error {
	token, description = strings.TrimSpace(token), strings.TrimSpace(description)
	if !deliveryTokenFormat.MatchString(token) || len(description) > 160 || deliveryTokenInText.MatchString(description) || strings.Contains(description, token) {
		return errors.New("invalid token or description")
	}
	result, status, err := deliveryTelegram(ctx, deliveryHTTP, token, "getMe", "application/json", strings.NewReader("{}"))
	var bot struct {
		ID int64 `json:"id"`
		IsBot bool `json:"is_bot"`
		Username string `json:"username"`
	}
	if err != nil || status != 200 || !result.OK || json.Unmarshal(result.Result,&bot) != nil || !bot.IsBot || bot.ID <= 0 {
		return errors.New("Telegram could not verify the bot")
	}
	deliveryMu.Lock()
	defer deliveryMu.Unlock()
	db := database.GetDB()
	var existing int64
	if err := db.Model(&model.DeliveryBot{}).Where("id = ?",bot.ID).Count(&existing).Error; err != nil || existing != 0 {
		return errors.New("bot already registered or storage unavailable; delete before adding again")
	}
	key, err := deliveryKey(true)
	if err != nil { return err }
	defer clear(key)
	encrypted, err := sealDeliveryToken(key, bot.ID, token)
	if err != nil { return errors.New("token encryption failed") }
	if err := db.Create(&model.DeliveryBot{ID: bot.ID, Username: bot.Username, Description: description, Ciphertext: encrypted}).Error; err != nil {
		return errors.New("bot registration failed")
	}
	return nil
}

func DeleteDeliveryBot(id int64) error {
	deliveryMu.Lock()
	defer deliveryMu.Unlock()
	return database.GetDB().Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("bot_id = ?",id).Delete(&model.DeliveryBinding{}).Error; err != nil { return err }
		if err := tx.Model(&model.DeliveryJob{}).Where("bot_id = ? AND state = ?",id,"pending").Updates(map[string]any{"state":"canceled","reason":"bot deleted"}).Error; err != nil { return err }
		return tx.Delete(&model.DeliveryBot{}, "id = ?",id).Error
	})
}

func SetDeliveryBinding(b model.DeliveryBinding) error {
	b.Host = ""
	if b.ActorID <= 0 || b.InboundID <= 0 || b.BotID <= 0 || !validDeliveryTransport(b.Transport) {
		return errors.New("invalid delivery binding")
	}
	deliveryMu.Lock()
	defer deliveryMu.Unlock()
	db := database.GetDB()
	var bot model.DeliveryBot
	var actor model.User
	var in model.Inbound
	if db.First(&bot,"id = ?",b.BotID).Error != nil || db.First(&actor,"id = ?",b.ActorID).Error != nil ||
		!actor.Enable || !actor.Can(model.PermCreateClient) || db.First(&in,"id = ?",b.InboundID).Error != nil || in.Protocol != model.OPENVPN {
		return errors.New("select an existing bot, permitted API operator and OpenVPN inbound")
	}
	if !actor.IsSuperAdmin {
		var n int64
		if db.Model(&model.InboundAccess{}).Where("user_id = ? AND inbound_id = ?",b.ActorID,b.InboundID).Count(&n).Error != nil || n == 0 {
			return errors.New("operator is not assigned to this inbound")
		}
	}
	// The panel-only UDP service is not enabled by this feature.
	if deliveryNeedsUDP(b.Transport) && !panelOpenVPNUDPEnabled(in.Id) { return errors.New("panel UDP is not enabled") }
	// New or materially changed assignments are always off. An unchanged
	// save preserves the current state; toggling is a separate operation.
	return db.Transaction(func(tx *gorm.DB) error {
		var old model.DeliveryBinding
		row := tx.Where("actor_id = ? AND inbound_id = ?",b.ActorID,b.InboundID).Limit(1).Find(&old)
		if row.Error != nil { return row.Error }
		b.ID=0
		b.Disabled=true
		b.Revision=uuid.NewString()
		if row.RowsAffected==1 {
			if old.BotID==b.BotID && old.Transport==b.Transport { return nil }
			// A changed destination must be explicitly re-enabled.
			if err:=cancelPendingDelivery(tx,old,"delivery settings changed");err!=nil { return err }
		}
		return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name:"actor_id"},{Name:"inbound_id"}},DoUpdates: clause.AssignmentColumns([]string{"bot_id","host","transport","revision","disabled"})}).Create(&b).Error
	})
}

func validDeliveryTransport(v string) bool { return v=="tcp" || v=="udp" || v=="both" }
func deliveryNeedsUDP(v string) bool { return v=="udp" || v=="both" }
func cancelPendingDelivery(tx *gorm.DB,b model.DeliveryBinding,reason string) error {
	return tx.Model(&model.DeliveryJob{}).Where("actor_id = ? AND inbound_id = ? AND state = ?",b.ActorID,b.InboundID,"pending").Updates(map[string]any{"state":"canceled","reason":reason}).Error
}

// The worker and this operation share a mutex: after a disable succeeds no
// further queued request can start. An already accepted Telegram message
// cannot be recalled.
func ToggleDeliveryBinding(id int, enabled bool) error {
	deliveryMu.Lock()
	defer deliveryMu.Unlock()
	return database.GetDB().Transaction(func(tx *gorm.DB) error {
		var b model.DeliveryBinding
		if err:=tx.First(&b,"id = ?",id).Error;err!=nil { return errors.New("assignment not found") }
		if b.Disabled==!enabled { return nil }
		if enabled {
			var in model.Inbound
			var actor model.User
			var bot model.DeliveryBot
			if tx.First(&in,"id = ?",b.InboundID).Error!=nil || in.Protocol!=model.OPENVPN || !in.Enable ||
				tx.First(&actor,"id = ?",b.ActorID).Error!=nil || !actor.Enable || !actor.Can(model.PermCreateClient) ||
				tx.First(&bot,"id = ?",b.BotID).Error!=nil || !validDeliveryTransport(b.Transport) {
				return errors.New("assignment is unavailable")
			}
			if !actor.IsSuperAdmin {
				var n int64
				if tx.Model(&model.InboundAccess{}).Where("user_id = ? AND inbound_id = ?",b.ActorID,b.InboundID).Count(&n).Error!=nil || n==0 { return errors.New("operator has no inbound access") }
			}
			if deliveryNeedsUDP(b.Transport) {
				var setting model.Setting
				if tx.Where("key = ?",panelOpenVPNUDPKey(in.Id)).First(&setting).Error!=nil || setting.Value!="true" { return errors.New("enable OpenVPN UDP first") }
			}
		}
		if err:=cancelPendingDelivery(tx,b,"automatic delivery disabled or changed");err!=nil { return err }
		return tx.Model(&b).Updates(map[string]any{"disabled":!enabled,"revision":uuid.NewString()}).Error
	})
}

func DeleteDeliveryBinding(id int) error {
	deliveryMu.Lock()
	defer deliveryMu.Unlock()
	return database.GetDB().Transaction(func(tx *gorm.DB) error {
		var b model.DeliveryBinding
		if err:=tx.First(&b,"id = ?",id).Error;err!=nil { return err }
		if err:=cancelPendingDelivery(tx,b,"assignment removed");err!=nil { return err }
		return tx.Delete(&b).Error
	})
}

func deliveryRecipient(comment string) (int64, bool) {
	m := deliveryComment.FindStringSubmatch(comment)
	if len(m) != 3 { return 0,false }
	if _, err := time.Parse("02-01-2006 15:04:05", m[2]); err != nil { return 0,false }
	id, err := strconv.ParseInt(m[1],10,64)
	return id, err == nil && id > 0 && id < 1<<52
}

func deliveryIdentity(c model.Client) string {
	sum := sha256.Sum256([]byte(c.SubID+"\x00"+c.ID+"\x00"+c.Email))
	return hex.EncodeToString(sum[:])
}

func deliveryAlert(key, detail string) {
	if err := setPanelAlert(database.GetDB(), model.PanelAlert{Key:"openvpn-delivery/"+key, Kind:"openvpn-delivery", Severity:3, Detail:detail}); err != nil {
		logger.Warning("OpenVPN delivery alert storage failed")
	}
}

// This hook never calls Telegram or changes the existing addClient response.
// Only a root-configured actor/inbound pair can initiate delivery. Never search
// for the last-created user or send to an ID from an unrelated request.
func EnqueueOpenVPNDelivery(actor int, posted *model.Inbound, requestHost string) {
	if actor <= 0 || posted == nil || database.GetDB() == nil { return }
	db := database.GetDB()
	var b model.DeliveryBinding
	binding := db.Where("actor_id = ? AND inbound_id = ?",actor,posted.Id).Limit(1).Find(&b)
	if binding.Error != nil { logger.Warning("OpenVPN delivery binding lookup failed"); return }
	if binding.RowsAffected != 1 || b.Disabled { return }
	fail := func(reason string) { deliveryAlert(fmt.Sprintf("inbound-%d",posted.Id),fmt.Sprintf("OpenVPN delivery inbound %d: %s",posted.Id,reason)) }
	var request struct { Clients []struct { Email string `json:"email"`; Comment string `json:"comment"`; SubID string `json:"subId"` } `json:"clients"` }
	if json.Unmarshal([]byte(posted.Settings),&request) != nil || len(request.Clients) != 1 {
		fail("expected one explicitly identified customer"); return
	}
	entry := request.Clients[0]
	recipient, ok := deliveryRecipient(entry.Comment)
	if !ok || entry.SubID == "" || strings.TrimSpace(entry.Email) == "" { fail("missing or invalid customer identity"); return }
	in, err := (&InboundService{}).GetInbound(posted.Id)
	if err != nil || in == nil || in.Protocol != model.OPENVPN || !in.Enable { fail("inbound unavailable"); return }
	clients, err := (&InboundService{}).GetClients(in)
	if err != nil { fail("account lookup failed"); return }
	var found *model.Client
	for i := range clients {
		c := &clients[i]
		if strings.EqualFold(c.Email,strings.TrimSpace(entry.Email)) && c.SubID == entry.SubID && c.Comment == entry.Comment && c.Enable {
			if found != nil { fail("ambiguous account"); return }
			found = c
		}
	}
	if found == nil || (found.TgID != 0 && found.TgID != recipient) { fail("stored identity mismatch"); return }
	requestHost = strings.TrimSpace(requestHost)
	if host,_,err:=net.SplitHostPort(requestHost);err==nil { requestHost=host }
	requestHost=strings.Trim(requestHost,"[]")
	if net.ParseIP(requestHost)==nil && !deliveryHostFormat.MatchString(requestHost) { requestHost="" }
	identity := deliveryIdentity(*found)
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d/%d/%d/%s",b.BotID,b.ActorID,b.InboundID,identity)))
	job := model.DeliveryJob{ID:hex.EncodeToString(sum[:]),ActorID:actor,InboundID:in.Id,BotID:b.BotID,BindingRevision:b.Revision,RequestHost:requestHost,Transport:b.Transport,Email:found.Email,Recipient:recipient,Identity:identity,State:"pending",NextAt:time.Now().UnixMilli()}
	if err := db.Clauses(clause.OnConflict{DoNothing:true}).Create(&job).Error; err != nil { fail("delivery persistence failed") }
}

func finishDelivery(j model.DeliveryJob, state, reason string, next, message int64) {
	finishDeliveryMessages(j,state,reason,next,message,0)
}

func finishDeliveryMessages(j model.DeliveryJob,state,reason string,next,message,second int64) {
	if err := database.GetDB().Model(&model.DeliveryJob{}).Where("id = ? AND state = ?",j.ID,"sending").
		Updates(map[string]any{"state":state,"reason":reason,"next_at":next,"message_id":message,"second_message_id":second}).Error; err != nil {
		logger.Warning("OpenVPN delivery result storage failed")
		return
	}
	if state == "failed" || state == "unknown" || state == "canceled" {
		deliveryAlert(j.ID,fmt.Sprintf("OpenVPN delivery inbound %d, job %.12s: %s",j.InboundID,j.ID,reason))
	}
}

func processOpenVPNDelivery(ctx context.Context) {
	deliveryMu.Lock()
	defer deliveryMu.Unlock()
	db := database.GetDB()
	if db == nil { return }
	now := time.Now().UnixMilli()
	// A crash or uncertain network outcome must never cause an automatic duplicate.
	var stale []model.DeliveryJob
	if db.Where("state = ? AND updated_at < ?","sending",now-120000).Limit(30).Find(&stale).Error == nil {
		for _, j := range stale { finishDelivery(j,"unknown","interrupted delivery; review manually",0,0) }
	}
	var j model.DeliveryJob
	due := db.Where("state = ? AND next_at <= ?","pending",now).Order("next_at, created_at").Limit(1).Find(&j)
	if due.Error != nil || due.RowsAffected != 1 { return }
	claim := db.Model(&model.DeliveryJob{}).Where("id = ? AND state = ?",j.ID,"pending").
		Updates(map[string]any{"state":"sending","attempts":gorm.Expr("attempts + 1")})
	if claim.Error != nil || claim.RowsAffected != 1 { return }
	j.Attempts++
	fail := func(reason string) { finishDelivery(j,"failed",reason,0,0) }
	if now-j.CreatedAt > deliveryMaxAge.Milliseconds() { fail("delivery expired; review manually"); return }
	var b model.DeliveryBinding
	var bot model.DeliveryBot
	var actor model.User
	if db.Where("actor_id = ? AND inbound_id = ?",j.ActorID,j.InboundID).First(&b).Error != nil ||
		b.Disabled || b.BotID != j.BotID || b.Revision != j.BindingRevision || db.First(&bot,"id = ?",j.BotID).Error != nil ||
		db.First(&actor,"id = ?",j.ActorID).Error != nil || !actor.Enable || !actor.Can(model.PermCreateClient) {
		finishDelivery(j,"canceled","bot or delivery assignment changed",0,0); return
	}
	if !actor.IsSuperAdmin {
		var n int64
		if db.Model(&model.InboundAccess{}).Where("user_id = ? AND inbound_id = ?",j.ActorID,j.InboundID).Count(&n).Error != nil || n == 0 {
			finishDelivery(j,"canceled","operator access changed",0,0); return
		}
	}
	in, err := (&InboundService{}).GetInbound(j.InboundID)
	if err != nil || in == nil || !in.Enable || in.Protocol != model.OPENVPN { fail("inbound unavailable"); return }
	clients, err := (&InboundService{}).GetClients(in)
	if err != nil { fail("account lookup failed"); return }
	matches := 0
	for _, c := range clients {
		id, ok := deliveryRecipient(c.Comment)
		if c.Enable && c.Email == j.Email && deliveryIdentity(c) == j.Identity && ok && id == j.Recipient &&
			(c.TgID == 0 || c.TgID == id) && (c.ExpiryTime <= 0 || c.ExpiryTime > now) { matches++ }
	}
	if matches != 1 { fail("account identity changed or account inactive"); return }
	transport:=j.Transport
	host:=j.RequestHost
	if transport=="" { // old queued jobs retain their original fallback.
		transport=b.Transport
		host=b.Host
	}
	if transport!=b.Transport || !validDeliveryTransport(transport) { fail("delivery transport changed"); return }
	if deliveryNeedsUDP(transport) && !panelOpenVPNUDPEnabled(in.Id) { fail("OpenVPN UDP is not enabled"); return }
	profiles,err:=deliveryProfiles(in,host,j.Email,transport)
	if err!=nil { fail("personal profile generation failed"); return }
	key, err := deliveryKey(false)
	if err != nil { fail("encryption key unavailable"); return }
	defer clear(key)
	token, err := openDeliveryToken(key,bot.ID,bot.Ciphertext)
	if err != nil { fail("bot token unavailable"); return }
	method,contentType,body,err:=deliveryDocumentRequest(j.Recipient,profiles)
	if err!=nil { fail("document preparation failed"); return }
	res,status,err:=deliveryTelegram(ctx,deliveryHTTP,token,method,contentType,body)
	if err==nil && status==200 && res.OK {
		if first,second,ok:=deliveryMessageIDs(res.Result,len(profiles));ok {
			finishDeliveryMessages(j,"sent","",0,first,second); return
		}
	}
	// Only an explicit rate-limit response proves the message was not accepted.
	if err == nil && status == 429 && !res.OK && res.ErrorCode == 429 {
		if j.Attempts >= deliveryMaxAttempts { fail("Telegram rate limit; retry budget exhausted"); return }
		delay := time.Duration(res.Parameters.RetryAfter)*time.Second
		if delay < time.Second { delay = time.Second }
		if delay > deliveryMaxAge { fail("Telegram rate limit exceeds delivery lifetime"); return }
		finishDelivery(j,"pending","Telegram rate limit",now+delay.Milliseconds(),0); return
	}
	if err == nil && !res.OK && status >= 400 && status < 500 && res.ErrorCode == status { fail(fmt.Sprintf("Telegram rejected delivery (HTTP %d)",status)); return }
	finishDelivery(j,"unknown","Telegram outcome unknown; automatic resend disabled",0,0)
}

type deliveryProfile struct { Transport,Content string }

// Render both profiles before uploading either: if one is unavailable no
// incomplete pair is sent. The normal renderer owns the endpoint selection.
func deliveryProfiles(in *model.Inbound,host,email,transport string) ([]deliveryProfile,error) {
	if !validDeliveryTransport(transport) { return nil,errors.New("invalid transport") }
	protocols:=[]string{transport}
	if transport=="both" { protocols=[]string{"tcp","udp"} }
	var ovpn OpenVpnService
	profiles:=make([]deliveryProfile,0,len(protocols))
	for _,proto:=range protocols {
		var content string
		var err error
		if proto=="udp" { content,err=ovpn.GeneratePanelUDPClientConfig(in,host,email) } else { content,err=ovpn.GenerateClientConfigForAccount(in,"tcp",host,email) }
		if err!=nil || !strings.Contains(content,"<auth-user-pass>") || len(content)>2<<20 { return nil,errors.New("personal profile unavailable") }
		profiles=append(profiles,deliveryProfile{Transport:proto,Content:content})
	}
	return profiles,nil
}

func deliveryDocumentRequest(recipient int64,profiles []deliveryProfile) (string,string,*bytes.Buffer,error) {
	if len(profiles)<1 || len(profiles)>2 { return "","",nil,errors.New("invalid profile count") }
	body:=new(bytes.Buffer)
	w:=multipart.NewWriter(body)
	if err:=w.WriteField("chat_id",strconv.FormatInt(recipient,10));err!=nil { return "","",nil,err }
	method:="sendDocument"
	if len(profiles)==2 {
		method="sendMediaGroup"
		media:=[]map[string]string{{"type":"document","media":"attach://tcp"},{"type":"document","media":"attach://udp"}}
		payload,err:=json.Marshal(media)
		if err!=nil { return "","",nil,err }
		if err=w.WriteField("media",string(payload));err!=nil { return "","",nil,err }
		if profiles[0].Transport!="tcp" || profiles[1].Transport!="udp" { return "","",nil,errors.New("invalid profile pair") }
	}
	for _,p:=range profiles {
		if p.Transport!="tcp" && p.Transport!="udp" { return "","",nil,errors.New("invalid document transport") }
		field:="document"
		if len(profiles)==2 { field=p.Transport }
		part,err:=w.CreateFormFile(field,"OpenVPN-"+strings.ToUpper(p.Transport)+".ovpn")
		if err!=nil { return "","",nil,err }
		if _,err=io.WriteString(part,p.Content);err!=nil { return "","",nil,err }
	}
	if err:=w.Close();err!=nil { return "","",nil,err }
	return method,w.FormDataContentType(),body,nil
}

func deliveryMessageIDs(raw json.RawMessage,count int) (int64,int64,bool) {
	type message struct { ID int64 `json:"message_id"` }
	if count==1 {
		var m message
		if json.Unmarshal(raw,&m)!=nil || m.ID<=0 { return 0,0,false }
		return m.ID,0,true
	}
	var ms []message
	if count!=2 || json.Unmarshal(raw,&ms)!=nil || len(ms)!=2 || ms[0].ID<=0 || ms[1].ID<=0 || ms[0].ID==ms[1].ID { return 0,0,false }
	return ms[0].ID,ms[1].ID,true
}

func RunOpenVPNDelivery(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done(): return
		case <-ticker.C: processOpenVPNDelivery(ctx)
		}
	}
}
