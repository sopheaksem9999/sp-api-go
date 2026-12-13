// Package attachments is the attachments module: a context-free core (Core)
// on the framework's storage disks, the HTTP functions under
// `/{table}/{rpc}/...` of `sp_attachments`, an S3 multipart client and an image
// resizer.
//
// Nothing in this file touches storage or the database, so every rule here is a
// unit test.
package attachments

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gabriel-vasile/mimetype"
)

// Visibilities are the values of `sp_attachments.visibility`.
var Visibilities = []string{"private", "public", "temp_private", "temp_public"}

// ValidVisibility reports whether v is one of Visibilities.
func ValidVisibility(v string) bool {
	for _, k := range Visibilities {
		if k == v {
			return true
		}
	}
	return false
}

// IsTemp reports whether a visibility is one of the temporary ones.
func IsTemp(visibility string) bool {
	return visibility == "temp_private" || visibility == "temp_public"
}

// IsPublicVisibility reports whether the visibility lives on the public disk.
func IsPublicVisibility(visibility string) bool {
	return visibility == "public" || visibility == "temp_public"
}

// DefaultBlockedExtensions are PHP's `attachments.blocked_extensions` default.
var DefaultBlockedExtensions = []string{
	"php", "php3", "php4", "php5", "php7", "php8", "phtml", "phar", "sh", "bash", "exe",
	"bat", "cmd", "cgi", "pl", "py", "jsp", "asp", "aspx", "pht", "phps",
}

// blockedMIMEs is PHP's fixed list. The comparison is exact on the normalized
// type, so `text/x-phpx` stays allowed.
var blockedMIMEs = map[string]bool{
	"application/x-php": true, "text/x-php": true, "application/x-httpd-php": true,
	"application/x-httpd-php-source": true, "application/x-sh": true, "text/x-shellscript": true,
	"application/x-executable": true, "application/x-msdownload": true, "application/x-bat": true,
	"application/x-csh": true,
}

// sniffedBlockedMIMEs are native executable types a content sniff can report that
// PHP's libmagic reports as `application/x-executable` / `x-msdownload`. They
// are refused only when sniffed, never when merely declared.
var sniffedBlockedMIMEs = map[string]bool{
	"application/x-dosexec": true, "application/x-elf": true, "application/x-sharedlib": true,
	"application/x-mach-binary": true, "application/vnd.microsoft.portable-executable": true,
	"application/x-msi": true,
}

// Policy is the upload policy: the block and allow lists.
type Policy struct {
	BlockedExtensions []string
	AllowedExtensions []string // empty: any extension
}

// NormalizeMIME is a media type reduced to what PHP compares: cut at the first
// `;`, ASCII whitespace trimmed, lowercased.
func NormalizeMIME(raw string) string {
	if i := strings.IndexByte(raw, ';'); i >= 0 {
		raw = raw[:i]
	}
	return strings.ToLower(strings.Trim(raw, " \t\r\n"))
}

// IsBlocked is PHP's AttachmentStorageService::isBlockedUpload: the extension
// (already lowercased) against the block and allow lists, then the type
// against the executable and script types.
func (p Policy) IsBlocked(extension, mimeType string) bool {
	for _, b := range p.BlockedExtensions {
		if b == extension {
			return true
		}
	}
	if len(p.AllowedExtensions) > 0 {
		allowed := false
		for _, a := range p.AllowedExtensions {
			if a == extension {
				allowed = true
				break
			}
		}
		if !allowed {
			return true
		}
	}
	return blockedMIMEs[NormalizeMIME(mimeType)]
}

// IsBlockedSniffed is IsBlocked for a type found by looking at the bytes.
func (p Policy) IsBlockedSniffed(extension, mimeType string) bool {
	return p.IsBlocked(extension, mimeType) || sniffedBlockedMIMEs[NormalizeMIME(mimeType)]
}

// SniffBytes is how much of a stored object is read to sniff its type
// (PHP AttachmentStorageService::SNIFF_BYTES).
const SniffBytes = 524288

// SniffMIME is the media type of the bytes by content, lowercased and without
// parameters. Unknown content is `application/octet-stream`.
func SniffMIME(b []byte) string {
	if len(b) > SniffBytes {
		b = b[:SniffBytes]
	}
	t := NormalizeMIME(mimetype.Detect(b).String())
	if t == "" {
		return "application/octet-stream"
	}
	return t
}

// Extension is the lowercased text after the last dot of name ("" without a
// dot), as PHP's pathinfo reads it.
func Extension(name string) string {
	name = name[strings.LastIndexAny(name, `/\`)+1:]
	i := strings.LastIndexByte(name, '.')
	if i < 0 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(name[i+1:]))
}

var keyExtension = regexp.MustCompile(`^[A-Za-z0-9]{1,16}$`)

// SafeExtension is the extension to put in a generated storage key: 1 to 16
// ASCII letters or digits, lowercased, else "".
func SafeExtension(name string) string {
	ext := Extension(name)
	if keyExtension.MatchString(ext) {
		return ext
	}
	return ""
}

// StoredFileName is the display name kept in `filename` for an HTTP upload: the
// last path component, control characters removed, at most 255 characters;
// "file" when nothing is left. It is only ever shown or sent in
// Content-Disposition, never used as a storage key.
func StoredFileName(raw string) string {
	base := raw[strings.LastIndexAny(raw, `/\`)+1:]
	var b strings.Builder
	for _, r := range base {
		if !unicode.IsControl(r) {
			b.WriteRune(r)
		}
	}
	name := strings.TrimSpace(b.String())
	if utf8.RuneCountInString(name) > 255 {
		name = string([]rune(name)[:255])
	}
	if name == "" {
		return "file"
	}
	return name
}

// NormalizeFileName is the `file_name` rule of the MCP tools (wire spec,
// "Argument string rules"): backslashes become slashes and the part after the
// last slash is kept; control characters (U+0000..U+001F, U+007F) go; trailing
// dots and spaces go; the result is trimmed and must have 1 to 255 characters.
// Leading dots are kept. false means the name is invalid.
func NormalizeFileName(raw string) (string, bool) {
	if !utf8.ValidString(raw) {
		return "", false
	}
	raw = strings.ReplaceAll(raw, `\`, "/")
	raw = raw[strings.LastIndexByte(raw, '/')+1:]
	var b strings.Builder
	for _, r := range raw {
		if r <= 0x1f || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	name := strings.TrimRight(b.String(), ". ")
	name = strings.TrimSpace(name)
	n := utf8.RuneCountInString(name)
	return name, n >= 1 && n <= 255
}

// ---------------------------------------------------------------------------
// Signed tokens (PHP: AttachmentPresignService, AttachmentPreviewUrlService)
// ---------------------------------------------------------------------------

func mac(appKey, payload string) string {
	h := hmac.New(sha256.New, []byte(appKey))
	h.Write([]byte(payload))
	return hex.EncodeToString(h.Sum(nil))
}

func equal(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// IssueUploadToken binds an upload to its key, disk, tenant and context ("" for a
// single upload, the multipart upload id for multipart, `mcp:...` for MCP). The
// format is PHP's: HMAC-SHA256 over `sp-upload|key|disk|tenant|context|expires`
// keyed with APP_KEY exactly as configured (the `base64:` prefix included).
func IssueUploadToken(appKey, key, disk, tenant, context string, expires int64) string {
	return mac(appKey, strings.Join([]string{"sp-upload", key, disk, tenant, context, strconv.FormatInt(expires, 10)}, "|"))
}

// VerifyUploadToken is false for an expired claim and for any other mismatch,
// compared in constant time.
func VerifyUploadToken(appKey, key, disk, tenant, context string, expires, now int64, token string) bool {
	if appKey == "" || expires < now {
		return false
	}
	return equal(IssueUploadToken(appKey, key, disk, tenant, context, expires), token)
}

// PreviewSignature is the signature of a preview URL: HMAC-SHA256 over
// `sp-preview|id|tenant|expires` (PHP AttachmentPreviewUrlService).
func PreviewSignature(appKey, id, tenant string, expires int64) string {
	return mac(appKey, strings.Join([]string{"sp-preview", id, tenant, strconv.FormatInt(expires, 10)}, "|"))
}

// VerifyPreview checks a preview signature before any lookup.
func VerifyPreview(appKey, id, tenant string, expires, now int64, signature string) bool {
	if appKey == "" || expires < now {
		return false
	}
	return equal(PreviewSignature(appKey, id, tenant, expires), signature)
}

// ---------------------------------------------------------------------------
// Storage keys
// ---------------------------------------------------------------------------

// NewKey is `{prefix}/{public|private}/YYYY/MM/DD/{uuid}[.ext]`
// (PHP generateStoragePath).
func NewKey(prefix string, public bool, date, uuid, extension string) string {
	side := "private"
	if public {
		side = "public"
	}
	name := uuid
	if extension != "" {
		name += "." + strings.TrimLeft(extension, ".")
	}
	return prefix + "/" + side + "/" + date + "/" + name
}

// KeyPattern builds the layout check of PHP isValidStoragePath.
func KeyPattern(prefix string) *regexp.Regexp {
	return regexp.MustCompile(`^` + regexp.QuoteMeta(prefix) + `/(public|private)/\d{4}/\d{2}/\d{2}/[0-9a-f\-]{36}(\.[A-Za-z0-9]{1,16})?$`)
}

// ---------------------------------------------------------------------------
// Served files
// ---------------------------------------------------------------------------

var inlineSafe = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "image/bmp": true}

// InlineSafe reports whether a type may be shown inline. Anything else
// (HTML, SVG, XML, scripts, PDF) is sent as a download, so an uploaded
// document can never run in the API's origin.
func InlineSafe(mime string) bool { return inlineSafe[NormalizeMIME(mime)] }

// ContentDisposition is `inline` (only for an inline-safe type, and only when
// asked) or `attachment`, with an ASCII fallback name and the RFC 5987 name.
func ContentDisposition(inline bool, mime, filename string) string {
	kind := "attachment"
	if inline && InlineSafe(mime) {
		kind = "inline"
	}
	name := StoredFileName(filename)
	var ascii, enc strings.Builder
	for _, r := range name {
		if r < 0x80 && r != '\\' && r != '%' && r != '"' {
			ascii.WriteRune(r)
		} else {
			ascii.WriteByte('_')
		}
	}
	for _, c := range []byte(name) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_' {
			enc.WriteByte(c)
		} else {
			fmt.Fprintf(&enc, "%%%02X", c)
		}
	}
	return fmt.Sprintf("%s; filename=\"%s\"; filename*=UTF-8''%s", kind, ascii.String(), enc.String())
}

// PercentEncode escapes all but the unreserved characters.
func PercentEncode(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
