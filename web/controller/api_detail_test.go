package controller

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestAPIDetailDoesNotChangeTraffic(t *testing.T) {
	end:=time.Now().Add(time.Minute)
	apiDetailConfig.Store(&apiDetailSettings{Enabled:true,IP:"192.0.2.6",Minutes:1,ExpiresAt:&end})
	t.Cleanup(func(){apiDetailConfig.Store(nil)})
	r:=gin.New()
	_ = r.SetTrustedProxies(nil)
	var result []byte
	r.Use(func(c *gin.Context){
		d:=beginAPIDetail(c,time.Now())
		c.Next()
		if d!=nil { result,_=json.Marshal(d.finish(c)) }
	})
	body:=`{"id":1,"settings":"{\"clients\":[{\"email\":\"test-user\",\"id\":\"stable-identity\",\"password\":\"secret-password\"}]}"}`
	response:=`{"success":true,"obj":{"id":"stable-identity","token":"secret-token","email":"test-user"}}`
	r.POST("/panel/api/inbounds/addClient",func(c *gin.Context){
		b,_:=io.ReadAll(c.Request.Body)
		if string(b)!=body {t.Error("request changed")}
		c.Data(http.StatusOK,"application/json",[]byte(response))
	})
	req:=httptest.NewRequest(http.MethodPost,"/panel/api/inbounds/addClient?token=secret-query",strings.NewReader(body))
	req.RemoteAddr="192.0.2.6:1234"
	req.Header.Set("Content-Type","application/json")
	req.Header.Set("Authorization","secret-header")
	w:=httptest.NewRecorder()
	r.ServeHTTP(w,req)
	if w.Body.String()!=response {t.Fatal("response changed")}
	for _,secret:=range []string{"secret-password","secret-token","secret-query","secret-header","stable-identity"} {
		if strings.Contains(string(result),secret) {t.Fatalf("sensitive value in audit: %s",secret)}
	}
	if !strings.Contains(string(result),"test-user") || strings.Count(string(result),apiDetailFingerprint("stable-identity"))!=2 {t.Fatalf("missing diagnostic identity correlation: %s",result)}
}

func TestAPIDetailLimitsAndExpiry(t *testing.T) {
	end:=time.Now().Add(-time.Second)
	apiDetailConfig.Store(&apiDetailSettings{Enabled:true,Minutes:1,ExpiresAt:&end})
	t.Cleanup(func(){apiDetailConfig.Store(nil)})
	if currentAPIDetailSettings().Enabled { t.Fatal("expired capture remains enabled") }
	var b apiDetailBuffer
	b.add([]byte(strings.Repeat("x",apiDetailLimit+1)))
	if len(b.data)!=apiDetailLimit || apiDetailBody(b,"application/json")!="[body exceeds capture limit]" {t.Fatal("capture not bounded")}
}
