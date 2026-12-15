package service

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/logger"
	"github.com/op/go-logging"
)

func TestDeliveryTokenEncryption(t *testing.T) {
	key := bytes.Repeat([]byte{7},32)
	token := "123456789:abcdefghijklmnopqrstuvwxyzABCD"
	a, err := sealDeliveryToken(key,123456789,token)
	if err != nil { t.Fatal(err) }
	b, err := sealDeliveryToken(key,123456789,token)
	if err != nil || bytes.Equal(a,b) || bytes.Contains(a,[]byte(token)) { t.Fatal("unsafe encryption") }
	got, err := openDeliveryToken(key,123456789,a)
	if err != nil || got != token { t.Fatal("round-trip failed") }
	if _, err := openDeliveryToken(key,123456780,a); err == nil { t.Fatal("bot identity not authenticated") }
	a[len(a)-1] ^= 1
	if _, err := openDeliveryToken(key,123456789,a); err == nil { t.Fatal("tampering accepted") }
}

func TestDeliveryRecipient(t *testing.T) {
	for _, tc := range []struct { comment string; want int64 } {
		{"New account created by 1234567890 at 10-12-2026 20:14:24",1234567890},
		{"New account created by 2345678901 at 10-12-2026 20:14:24",2345678901},
		{"New account created by 0 at 10-12-2026 20:14:24",0},
		{"New account created by 1 at 99-12-2026 20:14:24",0},
		{"prefix New account created by 123 at 10-12-2026 20:14:24",0},
		{"New account created by 123 at 10-12-2026 20:14:24 suffix",0},
		{"",0},
	} {
		got, ok := deliveryRecipient(tc.comment)
		if (tc.want > 0) != ok || (ok && got != tc.want) { t.Fatalf("unexpected parsing of %q",tc.comment) }
	}
}

func TestDeliveryEnqueueIdentifiesEachCustomer(t *testing.T) {
	logger.InitLogger(logging.CRITICAL)
	if err := database.InitDB(filepath.Join(t.TempDir(),"delivery.db")); err != nil { t.Fatal(err) }
	db := database.GetDB()
	const actor = 1
	in := model.Inbound{UserId:actor,Protocol:model.OPENVPN,Port:1194,Enable:true,Tag:"delivery-test"}
	clients := []model.Client{
		{Email:"alice",ID:"login-a",Password:"pass-a",Enable:true,SubID:"unique-a",Comment:"New account created by 1234567890 at 10-12-2026 20:14:24"},
		{Email:"bob",ID:"login-b",Password:"pass-b",Enable:true,SubID:"unique-b",Comment:"New account created by 2345678901 at 10-12-2026 20:14:24"},
	}
	encode := func(cs []model.Client) string {
		b,err := json.Marshal(map[string]any{"clients":cs})
		if err != nil { t.Fatal(err) }
		return string(b)
	}
	in.Settings = encode(clients)
	if err := db.Create(&in).Error; err != nil { t.Fatal(err) }
	if err := db.Create(&model.DeliveryBinding{ActorID:actor,InboundID:in.Id,BotID:100,Host:"vpn.example",Transport:"tcp",Revision:"test-revision"}).Error; err != nil { t.Fatal(err) }
	for _, c := range clients {
		posted := &model.Inbound{Id:in.Id,Settings:encode([]model.Client{c})}
		EnqueueOpenVPNDelivery(actor+1,posted,"vpn.example")
		EnqueueOpenVPNDelivery(actor,posted,"vpn.example")
		EnqueueOpenVPNDelivery(actor,posted,"vpn.example")
	}
	bad := clients[0]
	bad.Comment = clients[1].Comment
	EnqueueOpenVPNDelivery(actor,&model.Inbound{Id:in.Id,Settings:encode([]model.Client{bad})},"vpn.example")
	var jobs []model.DeliveryJob
	if err := db.Order("email").Find(&jobs).Error; err != nil { t.Fatal(err) }
	if len(jobs)!=2 || jobs[0].Email!="alice" || jobs[0].Recipient!=1234567890 || jobs[1].Email!="bob" || jobs[1].Recipient!=2345678901 {
		t.Fatal("delivery did not preserve the customer identities or deduplicate")
	}
	if jobs[0].RequestHost!="vpn.example" || jobs[0].Transport!="tcp" { t.Fatal("job must retain the request host and transport") }
	if err:=db.Model(&model.DeliveryBinding{}).Where("actor_id = ?",actor).Update("disabled",true).Error;err!=nil { t.Fatal(err) }
	EnqueueOpenVPNDelivery(actor,&model.Inbound{Id:in.Id,Settings:encode([]model.Client{bad})},"vpn.example")
	var alerts int64
	if err := db.Model(&model.PanelAlert{}).Where("kind = ?","openvpn-delivery").Count(&alerts).Error; err != nil || alerts!=1 {
		t.Fatal("mismatched recipient was not alerted")
	}
}

func TestDeliveryBotJSONNeverContainsCiphertext(t *testing.T) {
	b, err := json.Marshal(model.DeliveryBot{ID:1,Username:"test",Description:"sample",Ciphertext:[]byte("hidden-token")})
	if err != nil || bytes.Contains(b,[]byte("ciphertext")) || bytes.Contains(b,[]byte("hidden-token")) { t.Fatal("secret field leaked") }
}

func TestDeliveryPairMultipartAndResponse(t *testing.T) {
	profiles:=[]deliveryProfile{{"tcp","tcp test content"},{"udp","udp test content"}}
	method,ct,body,err:=deliveryDocumentRequest(12345,profiles)
	if err!=nil || method!="sendMediaGroup" { t.Fatalf("group request: %v",err) }
	_,params,err:=mime.ParseMediaType(ct)
	if err!=nil { t.Fatal(err) }
	reader:=multipart.NewReader(body,params["boundary"])
	fields:=map[string]string{}
	files:=map[string]string{}
	for {
		p,err:=reader.NextPart()
		if err==io.EOF { break }
		if err!=nil { t.Fatal(err) }
		b,err:=io.ReadAll(p)
		if err!=nil { t.Fatal(err) }
		fields[p.FormName()]=string(b)
		files[p.FormName()]=p.FileName()
	}
	if fields["chat_id"]!="12345" || fields["tcp"]!="tcp test content" || fields["udp"]!="udp test content" ||
		files["tcp"]!="OpenVPN-TCP.ovpn" || files["udp"]!="OpenVPN-UDP.ovpn" { t.Fatal("wrong paired files") }
	var media []map[string]string
	if json.Unmarshal([]byte(fields["media"]),&media)!=nil || len(media)!=2 || media[0]["media"]!="attach://tcp" || media[1]["media"]!="attach://udp" { t.Fatal("wrong attachment references") }
	if a,b,ok:=deliveryMessageIDs(json.RawMessage(`[{"message_id":10},{"message_id":11}]`),2);!ok || a!=10 || b!=11 { t.Fatal("pair result rejected") }
	if _,_,ok:=deliveryMessageIDs(json.RawMessage(`[{"message_id":10}]`),2);ok { t.Fatal("partial pair incorrectly accepted") }
	method,_,_,err=deliveryDocumentRequest(12345,profiles[:1])
	if err!=nil || method!="sendDocument" { t.Fatal("single profile contract changed") }
	if a,b,ok:=deliveryMessageIDs(json.RawMessage(`{"message_id":10}`),1);!ok || a!=10 || b!=0 { t.Fatal("single result rejected") }
}

func TestDeliveryDisablePreservesAssignmentAndCancelsPending(t *testing.T) {
	logger.InitLogger(logging.CRITICAL)
	if err:=database.InitDB(filepath.Join(t.TempDir(),"delivery-toggle.db"));err!=nil { t.Fatal(err) }
	db:=database.GetDB()
	b:=model.DeliveryBinding{ActorID:1,InboundID:1,BotID:100,Transport:"both",Revision:"old"}
	if err:=db.Create(&b).Error;err!=nil { t.Fatal(err) }
	job:=model.DeliveryJob{ID:"pending-test",ActorID:1,InboundID:1,BotID:100,State:"pending",BindingRevision:"old"}
	if err:=db.Create(&job).Error;err!=nil { t.Fatal(err) }
	if err:=ToggleDeliveryBinding(b.ID,false);err!=nil { t.Fatal(err) }
	if err:=db.First(&b,b.ID).Error;err!=nil || !b.Disabled || b.Transport!="both" || b.BotID!=100 || b.Revision=="old" { t.Fatal("disable lost assignment") }
	if err:=db.First(&job,"id = ?",job.ID).Error;err!=nil || job.State!="canceled" { t.Fatal("queued job not canceled") }
	if err:=ToggleDeliveryBinding(b.ID,false);err!=nil { t.Fatal("disable should be idempotent") }
	if err:=ToggleDeliveryBinding(b.ID,true);err==nil { t.Fatal("invalid assignment enabled") }
}

func TestDeliveryProfilesFollowNormalInboundEndpoint(t *testing.T) {
	logger.InitLogger(logging.CRITICAL)
	if err:=database.InitDB(filepath.Join(t.TempDir(),"delivery-profiles.db"));err!=nil { t.Fatal(err) }
	in:=ovpnInboundFor(`{"tlsCryptEnable":false,"caCert":"`+strings.ReplaceAll(ovpnTestCA,"\n",`\n`)+
		`","separatePorts":true,"tcpPort":443,"clients":[{"email":"alice","id":"login-a","password":"pw-a"}]}`)
	if err:=database.GetDB().Create(&model.Setting{Key:panelOpenVPNUDPKey(in.Id),Value:"true"}).Error;err!=nil { t.Fatal(err) }
	got,err:=deliveryProfiles(in,"vpn.example","alice","both")
	if err!=nil || len(got)!=2 { t.Fatalf("profile pair: %v",err) }
	ovpn:=&OpenVpnService{}
	tcp,err:=ovpn.GenerateClientConfigForAccount(in,"tcp","vpn.example","alice")
	if err!=nil || got[0].Content!=tcp || !strings.Contains(tcp,"remote vpn.example 443\n") { t.Fatal("TCP differs from standard profile") }
	udp,err:=ovpn.GeneratePanelUDPClientConfig(in,"vpn.example","alice")
	if err!=nil || got[1].Content!=udp || !strings.Contains(udp,"remote vpn.example 1195\n") { t.Fatal("UDP differs from standard profile") }
	in.Settings=strings.TrimSuffix(in.Settings,"}")+`,"externalProxy":[{"dest":"tunnel.example","port":9443}]}`
	got,err=deliveryProfiles(in,"vpn.example","alice","both")
	if err!=nil || len(got)!=2 { t.Fatalf("proxy pair: %v",err) }
	for _,p:=range got {
		if !strings.Contains(p.Content,"remote tunnel.example 9443\n") || !strings.Contains(p.Content,"<auth-user-pass>\nlogin-a\npw-a\n</auth-user-pass>") || strings.Contains(p.Content,"remote vpn.example") { t.Fatal("endpoint or customer identity differs") }
	}
	if err:=database.GetDB().Model(&model.Setting{}).Where("key = ?",panelOpenVPNUDPKey(in.Id)).Update("value","false").Error;err!=nil { t.Fatal(err) }
	if got,err:=deliveryProfiles(in,"vpn.example","alice","both");err==nil || len(got)!=0 { t.Fatal("partial pair returned while UDP disabled") }
}

func TestDeliveryAssignmentDefaultAndReenable(t *testing.T) {
	logger.InitLogger(logging.CRITICAL)
	if err:=database.InitDB(filepath.Join(t.TempDir(),"delivery-assignment.db"));err!=nil { t.Fatal(err) }
	db:=database.GetDB()
	var actor model.User
	if err:=db.Where("is_super_admin = ?",true).First(&actor).Error;err!=nil { t.Fatal(err) }
	in:=model.Inbound{UserId:actor.Id,Protocol:model.OPENVPN,Port:1194,Enable:true,Tag:"assignment-test",Settings:`{"clients":[]}`}
	if err:=db.Create(&in).Error;err!=nil { t.Fatal(err) }
	if err:=db.Create(&model.DeliveryBot{ID:100,Username:"testbot",Ciphertext:[]byte("fake")}).Error;err!=nil { t.Fatal(err) }
	b:=model.DeliveryBinding{ActorID:actor.Id,InboundID:in.Id,BotID:100,Transport:"tcp"}
	if err:=SetDeliveryBinding(b);err!=nil { t.Fatal(err) }
	if err:=db.Where("actor_id = ? AND inbound_id = ?",actor.Id,in.Id).First(&b).Error;err!=nil || !b.Disabled { t.Fatal("new assignment must be disabled") }
	if err:=ToggleDeliveryBinding(b.ID,true);err!=nil { t.Fatal(err) }
	if err:=db.First(&b,b.ID).Error;err!=nil || b.Disabled { t.Fatal("enable not persisted") }
	if err:=ToggleDeliveryBinding(b.ID,false);err!=nil { t.Fatal(err) }
	if err:=ToggleDeliveryBinding(b.ID,true);err!=nil { t.Fatal(err) }
	if err:=db.First(&b,b.ID).Error;err!=nil || b.Disabled || b.BotID!=100 { t.Fatal("re-enable lost assignment") }
	b.Transport="both"
	if err:=SetDeliveryBinding(b);err==nil { t.Fatal("UDP not available") }
	if err:=db.Create(&model.Setting{Key:panelOpenVPNUDPKey(in.Id),Value:"true"}).Error;err!=nil { t.Fatal(err) }
	if err:=SetDeliveryBinding(b);err!=nil { t.Fatal(err) }
	if err:=db.First(&b,b.ID).Error;err!=nil || !b.Disabled || b.Transport!="both" { t.Fatal("changed assignment must be disabled") }
	if err:=ToggleDeliveryBinding(b.ID,true);err!=nil { t.Fatal(err) }
}

func TestDeliveryDomainRouting(t *testing.T) {
	logger.InitLogger(logging.CRITICAL)
	if err:=database.InitDB(filepath.Join(t.TempDir(),"domain-routes.db"));err!=nil { t.Fatal(err) }
	db:=database.GetDB()
	for _,b:=range []model.DeliveryBinding{
		{ActorID:1,InboundID:1,BotID:100,Domain:"javaher.example",Revision:"a",Transport:"tcp"},
		{ActorID:1,InboundID:1,BotID:200,Domain:"umbrella.example",Revision:"b",Transport:"tcp"},
	} { if err:=db.Create(&b).Error;err!=nil { t.Fatal(err) } }
	for host,want:=range map[string]int64{"JAVAHER.example:5020":100,"umbrella.example":200,"unknown.example":0,"umbrella.example.evil":0} {
		got,err:=deliveryBindingForHost(db,1,1,host)
		if err!=nil || (want==0 && got!=nil) || (want!=0 && (got==nil || got.BotID!=want)) { t.Fatalf("route %s: %v %v",host,got,err) }
	}
	if err:=db.Create(&model.DeliveryBinding{ActorID:1,InboundID:1,Domain:"umbrella.example",BotID:300}).Error;err==nil { t.Fatal("duplicate domain accepted") }
	if reason:=telegramDeliveryReason(400,"Bad Request: chat not found","123456789:abcdefghijklmnopqrstuvwxyzABCD");!strings.Contains(reason,"chat not found") { t.Fatal(reason) }
}
