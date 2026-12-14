package attachments_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/sopheaksem9999/sp-api-go/modules/attachments"
)

type tokenFixture struct {
	AppKey string `json:"app_key"`
	Upload []struct {
		Key     string `json:"key"`
		Disk    string `json:"disk"`
		Tenant  string `json:"tenant"`
		Context string `json:"context"`
		Expires int64  `json:"expires"`
		Token   string `json:"token"`
	} `json:"upload"`
	Preview []struct {
		ID        string `json:"id"`
		Tenant    string `json:"tenant"`
		Expires   int64  `json:"expires"`
		Signature string `json:"signature"`
	} `json:"preview"`
}

func loadTokens(t *testing.T) tokenFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/php-tokens.json")
	if err != nil {
		t.Fatal(err)
	}
	var f tokenFixture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

// The fixture was made by PHP (AttachmentPresignService and
// AttachmentPreviewUrlService, hash_hmac with the raw APP_KEY string), so a
// match proves a token one side issues is accepted by the other.
func TestUploadTokensMatchThePHPFixture(t *testing.T) {
	f := loadTokens(t)
	for _, c := range f.Upload {
		if got := attachments.IssueUploadToken(f.AppKey, c.Key, c.Disk, c.Tenant, c.Context, c.Expires); got != c.Token {
			t.Errorf("token for %s = %s, PHP made %s", c.Key, got, c.Token)
		}
		if !attachments.VerifyUploadToken(f.AppKey, c.Key, c.Disk, c.Tenant, c.Context, c.Expires, c.Expires-10, c.Token) {
			t.Errorf("the PHP token for %s is refused", c.Key)
		}
		if attachments.VerifyUploadToken(f.AppKey, c.Key, c.Disk, c.Tenant, c.Context, c.Expires, c.Expires+1, c.Token) {
			t.Errorf("an expired token for %s is accepted", c.Key)
		}
		if attachments.VerifyUploadToken(f.AppKey, c.Key, c.Disk, c.Tenant+"x", c.Context, c.Expires, c.Expires-10, c.Token) {
			t.Errorf("a token for %s is accepted for another tenant", c.Key)
		}
		if attachments.VerifyUploadToken(f.AppKey, c.Key, c.Disk, c.Tenant, c.Context, c.Expires, c.Expires-10, strings.ToUpper(c.Token)+"0") {
			t.Errorf("a mangled token for %s is accepted", c.Key)
		}
	}
	if len(f.Upload) < 4 {
		t.Fatal("the fixture lost cases")
	}
}

func TestPreviewSignaturesMatchThePHPFixture(t *testing.T) {
	f := loadTokens(t)
	for _, c := range f.Preview {
		if got := attachments.PreviewSignature(f.AppKey, c.ID, c.Tenant, c.Expires); got != c.Signature {
			t.Errorf("signature for %s = %s, PHP made %s", c.ID, got, c.Signature)
		}
		if !attachments.VerifyPreview(f.AppKey, c.ID, c.Tenant, c.Expires, c.Expires-1, c.Signature) {
			t.Errorf("the PHP signature for %s is refused", c.ID)
		}
		if attachments.VerifyPreview(f.AppKey, c.ID, c.Tenant, c.Expires, c.Expires+1, c.Signature) {
			t.Errorf("an expired signature for %s is accepted", c.ID)
		}
		if attachments.VerifyPreview(f.AppKey, c.ID+"x", c.Tenant, c.Expires, c.Expires-1, c.Signature) {
			t.Errorf("a signature for %s is accepted for another id", c.ID)
		}
	}
}

func TestTokensNeedAnAppKey(t *testing.T) {
	if attachments.VerifyUploadToken("", "k", "d", "", "", 10, 5, attachments.IssueUploadToken("", "k", "d", "", "", 10)) {
		t.Error("a token is accepted with an empty APP_KEY")
	}
}

func TestBlockedExtensionsAndSniffedTypes(t *testing.T) {
	p := attachments.Policy{BlockedExtensions: attachments.DefaultBlockedExtensions}
	for _, ext := range []string{"php", "PHP", "phtml", "phar", "exe", "sh", "bat", "py", "jsp", "aspx"} {
		if !p.IsBlocked(strings.ToLower(ext), "") {
			t.Errorf(".%s must be blocked", ext)
		}
	}
	// PHP checks the last extension only: a double extension ends in a safe one.
	if p.IsBlocked("png", "image/png") {
		t.Error("a png is blocked")
	}
	if !p.IsBlocked("png", "application/x-php") {
		t.Error("php declared as a png is not blocked by its type")
	}
	// html and svg are allowed uploads (PHP's list); they are never shown inline.
	if p.IsBlocked("html", "text/html") || p.IsBlocked("svg", "image/svg+xml") {
		t.Error("html or svg is blocked: that is not PHP's default")
	}
	if !p.IsBlockedSniffed("bin", "application/x-dosexec") {
		t.Error("a sniffed Windows executable is not blocked")
	}
	if p.IsBlocked("bin", "application/x-dosexec") {
		t.Error("a declared type must not be blocked by the sniff-only list")
	}
	allow := attachments.Policy{AllowedExtensions: []string{"pdf"}}
	if !allow.IsBlocked("png", "image/png") || allow.IsBlocked("pdf", "application/pdf") {
		t.Error("the allow list does not hold")
	}
}

func TestSniffBeatsTheClientsWord(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02\x00\x00\x00\x90wS\xde")
	if got := attachments.SniffMIME(png); got != "image/png" {
		t.Errorf("sniffed %q", got)
	}
	if got := attachments.SniffMIME([]byte("<html><script>alert(1)</script></html>")); !strings.HasPrefix(got, "text/html") {
		t.Errorf("sniffed %q", got)
	}
	if got := attachments.SniffMIME([]byte{0, 1, 2, 3}); got != "application/octet-stream" {
		t.Errorf("sniffed %q", got)
	}
}

func TestInlineOnlyForSafeTypes(t *testing.T) {
	for mime, want := range map[string]bool{
		"image/png": true, "image/jpeg": true, "image/gif": true, "text/plain": false, "application/pdf": false,
		"text/html": false, "image/svg+xml": false, "application/xml": false, "application/javascript": false,
	} {
		if got := attachments.InlineSafe(mime); got != want {
			t.Errorf("InlineSafe(%s) = %v", mime, got)
		}
	}
	cd := attachments.ContentDisposition(true, "text/html", `evil".html`)
	if !strings.HasPrefix(cd, "attachment;") {
		t.Errorf("html served inline: %s", cd)
	}
	if strings.Contains(cd, `evil".`) {
		t.Errorf("a quote reached the header: %s", cd)
	}
}

func TestNormalizeFileName(t *testing.T) {
	for in, want := range map[string]string{
		`dir\sub/report.pdf`: "report.pdf", "a\x00b.txt": "ab.txt", "name. . ": "name", ".hidden": ".hidden",
	} {
		got, ok := attachments.NormalizeFileName(in)
		if !ok || got != want {
			t.Errorf("NormalizeFileName(%q) = %q, %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "...", "\xff.txt", strings.Repeat("a", 256)} {
		if _, ok := attachments.NormalizeFileName(in); ok {
			t.Errorf("NormalizeFileName(%q) is valid", in)
		}
	}
}

func TestKeyShapeIsFixed(t *testing.T) {
	key := attachments.NewKey("attachments", false, "2026/12/13", "3f2504e0-4f89-41d3-9a0c-0305e82c3301", "pdf")
	if key != "attachments/private/2026/12/13/3f2504e0-4f89-41d3-9a0c-0305e82c3301.pdf" {
		t.Fatalf("key = %s", key)
	}
	re := attachments.KeyPattern("attachments")
	if !re.MatchString(key) {
		t.Error("the pattern refuses a generated key")
	}
	for _, bad := range []string{"../" + key, "other/" + key, strings.Replace(key, "private", "..", 1), key + "/x", "attachments/private/x"} {
		if re.MatchString(bad) {
			t.Errorf("the pattern accepts %q", bad)
		}
	}
}

func TestImageSizesParse(t *testing.T) {
	got, err := attachments.ParseImageSizes("thumb:150x150:crop, medium:800x:contain,tall:x600")
	if err != nil {
		t.Fatal(err)
	}
	if got["thumb"] != (attachments.ImageSize{Width: 150, Height: 150, Fit: "crop"}) ||
		got["medium"].Width != 800 || got["medium"].Height != 0 || got["tall"].Height != 600 {
		t.Fatalf("sizes = %+v", got)
	}
	if _, err := attachments.ParseImageSizes("bad"); err == nil {
		t.Error("a malformed size is accepted")
	}
}
