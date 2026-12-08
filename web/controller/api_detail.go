package controller

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/mhsanaei/3x-ui/v2/logger"
)

const apiDetailLimit = 32 << 10

type apiDetailSettings struct {
	Enabled bool       `json:"enabled"`
	IP string          `json:"ip"`
	Minutes int        `json:"minutes"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
}

var apiDetailConfig atomic.Pointer[apiDetailSettings]
var apiDetailKey = func() []byte {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil
	}
	return key
}()

func currentAPIDetailSettings() apiDetailSettings {
	p := apiDetailConfig.Load()
	if p == nil {
		return apiDetailSettings{Minutes: 30}
	}
	out := *p
	if out.ExpiresAt == nil || !time.Now().Before(*out.ExpiresAt) {
		out.Enabled = false
		out.ExpiresAt = nil
	}
	return out
}

func (a *SalesController) apiDetailSettings(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	jsonObj(c, currentAPIDetailSettings(), nil)
}

func (a *SalesController) saveAPIDetailSettings(c *gin.Context) {
	var next apiDetailSettings
	if !bindSales(c, &next) {
		return
	}
	next.IP = strings.TrimSpace(next.IP)
	if next.IP != "" {
		ip := net.ParseIP(next.IP)
		if ip == nil {
			jsonMsg(c, "", errors.New("invalid capture IP"))
			return
		}
		next.IP = ip.String()
	}
	if next.Minutes < 1 || next.Minutes > 120 {
		jsonMsg(c, "", errors.New("capture duration must be 1–120 minutes"))
		return
	}
	next.ExpiresAt = nil
	if next.Enabled {
		end := time.Now().UTC().Add(time.Duration(next.Minutes) * time.Minute)
		next.ExpiresAt = &end
	}
	apiDetailConfig.Store(&next)
	c.Header("Cache-Control", "no-store")
	jsonObj(c, currentAPIDetailSettings(), nil)
}

// A bounded tee observes reads without consuming or replacing the request body.
// Capture neither changes response bytes nor forces a flush.
type apiDetailBuffer struct {
	data []byte
	total int64
}
func (b *apiDetailBuffer) add(p []byte) {
	b.total += int64(len(p))
	if left := apiDetailLimit-len(b.data); left > 0 {
		b.data = append(b.data, p[:min(left,len(p))]...)
	}
}
type apiDetailReader struct {
	io.ReadCloser
	buf *apiDetailBuffer
}
func (r apiDetailReader) Read(p []byte) (int,error) {
	n, err := r.ReadCloser.Read(p)
	r.buf.add(p[:n])
	return n,err
}
type apiDetailWriter struct {
	gin.ResponseWriter
	buf *apiDetailBuffer
	start time.Time
	first *float64
	failed bool
}
func (w *apiDetailWriter) mark() {
	if w.first == nil {
		ms := float64(time.Since(w.start))/float64(time.Millisecond)
		w.first = &ms
	}
}
func (w *apiDetailWriter) Write(p []byte)(int,error) {
	w.mark()
	n,err := w.ResponseWriter.Write(p)
	w.buf.add(p[:n])
	w.failed = w.failed || err != nil
	return n,err
}
func (w *apiDetailWriter) WriteString(p string)(int,error) {
	w.mark()
	n,err := w.ResponseWriter.WriteString(p)
	w.buf.add([]byte(p[:n]))
	w.failed = w.failed || err != nil
	return n,err
}
type apiDetailCapture struct {
	req apiDetailBuffer
	res apiDetailBuffer
	writer *apiDetailWriter
}
func beginAPIDetail(c *gin.Context, started time.Time) *apiDetailCapture {
	cfg := currentAPIDetailSettings()
	path := c.Request.URL.Path
	// Exclude the diagnostic viewer itself and recovery/configuration downloads.
	if !cfg.Enabled || (!strings.Contains(path,"/panel/api/") && !strings.HasSuffix(path,"/login")) {
		return nil
	}
	if cfg.IP != "" && cfg.IP != c.ClientIP() {
		return nil
	}
	d := &apiDetailCapture{}
	if c.Request.Body != nil {
		c.Request.Body = apiDetailReader{c.Request.Body,&d.req}
	}
	d.writer = &apiDetailWriter{ResponseWriter:c.Writer,buf:&d.res,start:started}
	c.Writer = d.writer
	return d
}

func apiDetailMedia(value string) string {
	kind,_,err := mime.ParseMediaType(value)
	if err != nil { return "" }
	switch kind {
	case "application/json","application/x-www-form-urlencoded","multipart/form-data","text/plain","text/html","application/octet-stream":
		return kind
	default:
		return "other"
	}
}
func (d *apiDetailCapture) finish(c *gin.Context) *logger.RequestDetail {
	reqKind := apiDetailMedia(c.Request.Header.Get("Content-Type"))
	resKind := apiDetailMedia(c.Writer.Header().Get("Content-Type"))
	params := map[string]any{}
	for _, p := range c.Params { params[p.Key] = p.Value }
	return &logger.RequestDetail{
		RequestType:reqKind,ResponseType:resKind,
		Query:apiDetailValues(c.Request.URL.Query()), Params:apiDetailSanitize("",params,0),
		Request:apiDetailBody(d.req,reqKind), Response:apiDetailBody(d.res,resKind),
		RequestBytes:d.req.total,ResponseBytes:d.res.total,FirstWriteMS:d.writer.first,
		RequestTruncated:d.req.total>int64(len(d.req.data)),ResponseTruncated:d.res.total>int64(len(d.res.data)),
		WriteError:d.writer.failed,ContextCanceled:c.Request.Context().Err()!=nil,
	}
}

func apiDetailFingerprint(value string) string {
	if apiDetailKey == nil { return "[redacted]" }
	mac := hmac.New(sha256.New,apiDetailKey)
	_,_ = mac.Write([]byte(value))
	return "hmac:"+hex.EncodeToString(mac.Sum(nil)[:12])
}

func apiDetailKeyName(key string) string {
	return strings.ToLower(strings.NewReplacer("_","","-","",".","").Replace(key))
}
var apiDetailSafeName = regexp.MustCompile("^[A-Za-z][A-Za-z0-9_.-]{0,63}$")
var apiDetailSafeValue = regexp.MustCompile("^[A-Za-z0-9_@.+:/ -]{1,128}$")
func apiDetailSanitize(key string, value any, depth int) any {
	if depth>12 { return "[depth limit]" }
	k:=apiDetailKeyName(key)
	// Never log authentication material, even if embedded inside JSON strings.
	for _, word := range []string{"password","passwd","token","secret","cookie","authorization","privatekey","presharedkey","apikey","credential","certificate","tlscrypt","publickey","auth","psk","pin","otp","key"} {
		if strings.Contains(k,word) { return "[redacted]" }
	}
	switch k {
	case "subid","uuid","clientid","vpnusername","username","subscription","suburl","url","link","config","qr","code":
		if v,ok:=value.(string);ok { return apiDetailFingerprint(v) }
		return "[redacted]"
	}
	switch v:=value.(type) {
	case map[string]any:
		out:=map[string]any{}
		for name,item:=range v {
			safe:=name
			if !apiDetailSafeName.MatchString(name) { safe=apiDetailFingerprint(name) }
			out[safe]=apiDetailSanitize(name,item,depth+1)
		}
		return out
	case []any:
		out:=make([]any,len(v))
		for i,item:=range v { out[i]=apiDetailSanitize(key,item,depth+1) }
		return out
	case string:
		if v=="" { return "" }
		// Inbound settings and other API fields contain JSON-encoded strings.
		trim:=strings.TrimSpace(v)
		if strings.HasPrefix(trim,"{") || strings.HasPrefix(trim,"[") {
			if parsed,ok:=apiDetailJSON([]byte(trim));ok {
				return map[string]any{"decodedJSON":apiDetailSanitize(key,parsed,depth+1)}
			}
		}
		// Only known non-secret scalar fields are retained literally. Unknown
		// strings, free-form messages and connection identities are fingerprints.
		switch k {
		case "email","protocol","method","network","flow","security","encryption","type","status","trafficreset","enable","limitip","totalgb","expirytime","port","inboundid","actorid","accountid","reset","up","down","alltime","createdat","updatedat":
			if apiDetailSafeValue.MatchString(v) && !strings.Contains(v,"://") { return v }
		}
		return apiDetailFingerprint(v)
	default:
		return value
	}
}
func apiDetailJSON(data []byte)(any,bool) {
	dec:=json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err:=dec.Decode(&v);err!=nil { return nil,false }
	var extra any
	if err:=dec.Decode(&extra);err!=io.EOF { return nil,false }
	return v,true
}
func apiDetailBound(value any) any {
	data,err:=json.Marshal(value)
	if err!=nil || len(data)>apiDetailLimit { return "[sanitized content exceeds capture limit]" }
	return value
}
func apiDetailValues(values url.Values) any {
	m:=map[string]any{}
	for k,vs:=range values {
		if len(vs)==1 { m[k]=vs[0] } else {
			list:=make([]any,len(vs))
			for i,v:=range vs { list[i]=v }
			m[k]=list
		}
	}
	return apiDetailBound(apiDetailSanitize("",m,0))
}
func apiDetailBody(b apiDetailBuffer,kind string) any {
	if b.total==0 { return nil }
	if b.total>int64(len(b.data)) { return "[body exceeds capture limit]" }
	switch kind {
	case "application/json":
		if v,ok:=apiDetailJSON(b.data);ok { return apiDetailBound(apiDetailSanitize("",v,0)) }
	case "application/x-www-form-urlencoded":
		if v,err:=url.ParseQuery(string(b.data));err==nil { return apiDetailValues(v) }
	}
	// Binary, multipart, invalid or free-form bodies are never copied to logs.
	return "[body not safely decodable]"
}
