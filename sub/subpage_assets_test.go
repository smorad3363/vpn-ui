package sub

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
)

func TestSubscriptionHTMLAssetsAtEveryBasePath(t *testing.T) {
	for _, path := range []string{"/", "/sub/", "/custom/sub/"} {
		t.Run(path, func(t *testing.T) {
			newSubTestDB(t)
			if err := database.GetDB().Create(&model.Setting{Key: "subPath", Value: path}).Error; err != nil {
				t.Fatal(err)
			}
			const sid = "asset-regression-test"
			const email = "asset-regression-user"
			ib := seedSubInbound(t, model.VLESS, 40101, "Test", subClient(email, sid))
			seedTraffic(t, ib.Id, email, 0, 0, gb, 0)

			engine, err := NewServer().initRouter()
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodGet, path+sid, nil)
			req.Header.Set("Accept", "text/html")
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("subscription page: HTTP %d", w.Code)
			}
			html := w.Body.String()
			assets := regexp.MustCompile(`(?:src|href)="([^"]*assets/[^"]+)"`).FindAllStringSubmatch(html, -1)
			if len(assets) == 0 || !strings.Contains(html, "subscription.js") {
				t.Fatal("subscription page did not render its assets")
			}
			for _, asset := range assets {
				if !strings.HasPrefix(asset[1], path+"assets/") {
					t.Errorf("asset URL %q is not under %q", asset[1], path+"assets/")
					continue
				}
				rec := httptest.NewRecorder()
				engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, asset[1], nil))
				if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
					t.Errorf("asset %q: HTTP %d, bytes %d", asset[1], rec.Code, rec.Body.Len())
				}
			}
		})
	}
}
