package controller

import (
 "encoding/json"
 "fmt"
 "net/http/httptest"
 "path/filepath"
 "strings"
 "testing"

 "github.com/gin-gonic/gin"
 "github.com/mhsanaei/3x-ui/v2/database"
 "github.com/mhsanaei/3x-ui/v2/database/model"
 "github.com/mhsanaei/3x-ui/v2/logger"
 "github.com/op/go-logging"
)

func TestPanelAlertsArchive(t *testing.T) {
 logger.InitLogger(logging.CRITICAL)
 if err := database.InitDB(filepath.Join(t.TempDir(), "alerts.db")); err != nil { t.Fatal(err) }
 db := database.GetDB()
 items := []model.PanelAlert{{Key:"old", Seen:true, Severity:4, At:1}}
 for i:=0;i<305;i++ { items=append(items,model.PanelAlert{Key:fmt.Sprintf("alert-%03d",i),Severity:2,At:int64(i+2)}) }
 items=append(items,model.PanelAlert{Key:"critical",Severity:4,At:1000})
 if err:=db.CreateInBatches(items,50).Error;err!=nil {t.Fatal(err)}
 type result struct {
  Success bool `json:"success"`
  Obj struct {
   Alerts []model.PanelAlert `json:"alerts"`
   UnreadCount int `json:"unreadCount"`
   ArchiveCount int `json:"archiveCount"`
   CriticalUnread int `json:"criticalUnread"`
   Page int `json:"page"`
  } `json:"obj"`
 }
 call:=func(user *model.User,method,path,body string) result {
  t.Helper()
  r:=gin.New()
  r.Use(withUser(user))
  base:=&BaseController{}
  NewSalesController(r.Group("/panel",base.checkLogin))
  req:=httptest.NewRequest(method,"/panel/sales"+path,strings.NewReader(body))
  req.Header.Set("X-Requested-With","XMLHttpRequest")
  req.Header.Set("Content-Type","application/json")
  w:=httptest.NewRecorder();r.ServeHTTP(w,req)
  var res result
  if err:=json.Unmarshal(w.Body.Bytes(),&res);err!=nil{t.Fatalf("%v: %s",err,w.Body.String())}
  return res
 }
 admin:=&model.User{Id:1,IsSuperAdmin:true,Enable:true}
 get:=func(q string) result {t.Helper();r:=call(admin,"GET","/alerts"+q,"");if !r.Success{t.Fatal("list failed",q)};return r}
 post:=func(body string) bool {return call(admin,"POST","/seen",body).Success}
 a:=get("?view=unread").Obj
 if a.UnreadCount!=306 || a.ArchiveCount!=1 || a.CriticalUnread!=1 || len(a.Alerts)!=50 || a.Alerts[0].Key!="critical"{t.Fatalf("bad unread result %+v",a)}
 if !post(`{"key":"critical"}`){t.Fatal("single mark failed")}
 a=get("?view=unread").Obj
 if a.UnreadCount!=305 || a.CriticalUnread!=0 || a.ArchiveCount!=2 {t.Fatal("single mark did not archive")}
 for _,item:=range a.Alerts {if item.Seen {t.Fatal("seen item in unread")}}
 if a=get("?view=archive").Obj;len(a.Alerts)!=2 || !a.Alerts[0].Seen || a.Alerts[0].Key!="critical"{t.Fatal("archive wrong")}
 if post(`{}`) || post(`{"key":"old","all":true}`) {t.Fatal("ambiguous request accepted")}
 for _,user:=range []*model.User{nil,{Id:2,Enable:true,IsReseller:true}} {
  if call(user,"POST","/seen",`{"all":true}`).Success || call(user,"GET","/alerts?view=archive","").Success {t.Fatal("unauthorized alerts access")}
 }
 if !post(`{"all":true}`) || !post(`{"all":true}`) {t.Fatal("mark all failed")}
 if a=get("?view=unread").Obj;a.UnreadCount!=0 || a.ArchiveCount!=307 || len(a.Alerts)!=0 {t.Fatal("mark all did not include off-page alerts")}
 if a=get("?view=archive&page=999").Obj;a.Page!=7 || len(a.Alerts)!=7 {t.Fatal("archive pagination wrong")}
 var n int64
 if err:=db.Model(&model.PanelAlert{}).Count(&n).Error;err!=nil || n!=307 {t.Fatal("history lost",n,err)}
 if a=get("").Obj;len(a.Alerts)!=300 {t.Fatal("legacy list contract changed")}
 if err:=db.Create(&model.PanelAlert{Key:"new",At:2000,Severity:4}).Error;err!=nil{t.Fatal(err)}
 if a=get("?view=unread").Obj;a.UnreadCount!=1||a.CriticalUnread!=1||a.Alerts[0].Key!="new" {t.Fatal("new alert missing")}
}
