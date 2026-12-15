package attachments

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/config"
)

// Table names (PHP config/sp-attachments.php).
const (
	Table        = "sp_attachments"
	FoldersTable = "sp_attachment_folders"
	LinksTable   = "sp_attachment_links"
)

// ImageSize is a named size a client may ask for (PHP `attachments.image_sizes`).
type ImageSize struct {
	Width, Height int    // 0: unset
	Fit           string // "contain" or "crop"; "" keeps the request's
}

// Settings are the module settings, read once from the environment.
type Settings struct {
	AppKey string // APP_KEY, used as configured (PHP hashes with the raw `base64:...` string)

	// UUIDKeys: the keys of sp_attachments and sp_attachment_folders are UUIDs
	// (SP_API_ID_TYPE=uuid); otherwise auto-incrementing integers. PHP's
	// migration and config follow record.id_type the same way.
	UUIDKeys    bool
	DiskPublic  string // SP_ATTACHMENTS_DISK_PUBLIC: the disk of `public` and `temp_public` files
	DiskPrivate string // SP_ATTACHMENTS_DISK_PRIVATE: the disk of `private` and `temp_private` files

	MaxUploadBytes    int64  // SP_ATTACHMENTS_MAX_UPLOAD_KB (kilobytes, PHP `max_upload_size`)
	TempLifetime      int    // SP_ATTACHMENTS_TEMP_LIFETIME_MINUTES
	DefaultTempVis    string // SP_ATTACHMENTS_DEFAULT_TEMP_VISIBILITY
	MaxTempTimeoutMin int    // SP_ATTACHMENTS_MAX_TEMP_TIMEOUT_MINUTES
	ProtectTempPublic bool   // SP_ATTACHMENTS_PROTECT_TEMP_PUBLIC_VIA_DOWNLOAD
	URLStrategy       string // SP_ATTACHMENTS_URL_STRATEGY: auto, api, temporary, direct
	TemporaryURLTTL   int    // SP_ATTACHMENTS_TEMPORARY_URL_TTL_MINUTES
	// SoftDeletes turns soft deletes on for sp_attachments and sp_attachment_folders
	// (SP_ATTACHMENTS_SOFT_DELETES, off by default). The host owns the `deleted_at`
	// column. Trashed rows are hidden from every read and keep their file.
	SoftDeletes        bool                 // SP_ATTACHMENTS_SOFT_DELETES
	FolderDeleteStrict bool                 // SP_ATTACHMENTS_FOLDER_DELETE_STRATEGY=restrict
	ValidateFolder     bool                 // SP_ATTACHMENTS_VALIDATE_FOLDER_EXISTS
	ValidateRecord     bool                 // SP_ATTACHMENTS_VALIDATE_RECORD_EXISTS
	FailUnknownTables  bool                 // SP_ATTACHMENTS_FAIL_UNKNOWN_RECORD_TABLES
	Policy             Policy               // SP_ATTACHMENTS_BLOCKED_EXTENSIONS, SP_ATTACHMENTS_ALLOWED_EXTENSIONS
	ImageSizes         map[string]ImageSize // SP_ATTACHMENTS_IMAGE_SIZES: `thumb:150x150:crop,medium:800x:contain`

	ReadResizing        bool     // SP_ATTACHMENTS_READ_RESIZING
	ReadResizeMin       int      // SP_ATTACHMENTS_READ_RESIZING_MIN
	ReadResizeMax       int      // SP_ATTACHMENTS_READ_RESIZING_MAX
	ReadResizeFormats   []string // SP_ATTACHMENTS_READ_RESIZING_FORMATS
	ReadResizeCache     bool     // SP_ATTACHMENTS_READ_RESIZE_CACHE
	ReadResizeCacheDisk string   // SP_ATTACHMENTS_READ_RESIZE_CACHE_DISK
	ReadResizeCacheTTL  int      // SP_ATTACHMENTS_READ_RESIZE_CACHE_TTL_MINUTES
	ReadResizeMaxAge    int      // SP_ATTACHMENTS_READ_RESIZE_CACHE_MAX_AGE seconds
	MaxPixels           int64    // SP_ATTACHMENTS_MAX_PIXELS: an image over this many pixels is never decoded

	DirectUpload      bool   // SP_ATTACHMENTS_DIRECT_UPLOAD_ENABLED (off by default)
	PresignTTL        int    // SP_ATTACHMENTS_DIRECT_UPLOAD_PRESIGN_TTL_SECONDS
	MultipartPartSize int64  // SP_ATTACHMENTS_DIRECT_UPLOAD_MIN_MULTIPART_SIZE_BYTES
	StoragePrefix     string // SP_ATTACHMENTS_DIRECT_UPLOAD_STORAGE_PREFIX

	PreviewURLEnabled bool // SP_ATTACHMENTS_PREVIEW_URL_ENABLED
	PreviewURLTTL     int  // SP_ATTACHMENTS_PREVIEW_URL_TTL_SECONDS

	TenantColumn string // set from the package config when tenancy is on

	sizesErr error
}

// ReadSettings reads the module settings.
func ReadSettings(env *config.Env) Settings {
	s := Settings{
		UUIDKeys:    strings.EqualFold(env.String("SP_API_ID_TYPE", "integer"), "uuid"),
		AppKey:      env.String("APP_KEY", ""),
		DiskPublic:  env.String("SP_ATTACHMENTS_DISK_PUBLIC", "public"),
		DiskPrivate: env.String("SP_ATTACHMENTS_DISK_PRIVATE", "local"),

		MaxUploadBytes:     int64(env.Int("SP_ATTACHMENTS_MAX_UPLOAD_KB", 10240)) * 1024,
		TempLifetime:       env.Int("SP_ATTACHMENTS_TEMP_LIFETIME_MINUTES", 1440),
		DefaultTempVis:     env.String("SP_ATTACHMENTS_DEFAULT_TEMP_VISIBILITY", "temp_private"),
		MaxTempTimeoutMin:  env.Int("SP_ATTACHMENTS_MAX_TEMP_TIMEOUT_MINUTES", 43200),
		ProtectTempPublic:  env.Bool("SP_ATTACHMENTS_PROTECT_TEMP_PUBLIC_VIA_DOWNLOAD", false),
		URLStrategy:        env.String("SP_ATTACHMENTS_URL_STRATEGY", "auto"),
		TemporaryURLTTL:    env.Int("SP_ATTACHMENTS_TEMPORARY_URL_TTL_MINUTES", 5),
		SoftDeletes:        env.Bool("SP_ATTACHMENTS_SOFT_DELETES", false),
		FolderDeleteStrict: strings.EqualFold(env.String("SP_ATTACHMENTS_FOLDER_DELETE_STRATEGY", "legacy"), "restrict"),
		ValidateFolder:     env.Bool("SP_ATTACHMENTS_VALIDATE_FOLDER_EXISTS", false),
		ValidateRecord:     env.Bool("SP_ATTACHMENTS_VALIDATE_RECORD_EXISTS", false),
		FailUnknownTables:  env.Bool("SP_ATTACHMENTS_FAIL_UNKNOWN_RECORD_TABLES", false),
		Policy: Policy{
			BlockedExtensions: lowerList(env.String("SP_ATTACHMENTS_BLOCKED_EXTENSIONS", strings.Join(DefaultBlockedExtensions, ","))),
			AllowedExtensions: lowerList(env.String("SP_ATTACHMENTS_ALLOWED_EXTENSIONS", "")),
		},
		ReadResizing:        env.Bool("SP_ATTACHMENTS_READ_RESIZING", false),
		ReadResizeMin:       env.Int("SP_ATTACHMENTS_READ_RESIZING_MIN", 32),
		ReadResizeMax:       env.Int("SP_ATTACHMENTS_READ_RESIZING_MAX", 2000),
		ReadResizeFormats:   lowerList(env.String("SP_ATTACHMENTS_READ_RESIZING_FORMATS", "webp,jpg,jpeg,png,gif")),
		ReadResizeCache:     env.Bool("SP_ATTACHMENTS_READ_RESIZE_CACHE", false),
		ReadResizeCacheDisk: env.String("SP_ATTACHMENTS_READ_RESIZE_CACHE_DISK", "public"),
		ReadResizeCacheTTL:  env.Int("SP_ATTACHMENTS_READ_RESIZE_CACHE_TTL_MINUTES", 10080),
		ReadResizeMaxAge:    env.Int("SP_ATTACHMENTS_READ_RESIZE_CACHE_MAX_AGE", 0),
		MaxPixels:           int64(env.Int("SP_ATTACHMENTS_MAX_PIXELS", 40_000_000)),

		DirectUpload:      env.Bool("SP_ATTACHMENTS_DIRECT_UPLOAD_ENABLED", false),
		PresignTTL:        env.Int("SP_ATTACHMENTS_DIRECT_UPLOAD_PRESIGN_TTL_SECONDS", 1800),
		MultipartPartSize: int64(env.Int("SP_ATTACHMENTS_DIRECT_UPLOAD_MIN_MULTIPART_SIZE_BYTES", 104857600)),
		StoragePrefix:     strings.Trim(env.String("SP_ATTACHMENTS_DIRECT_UPLOAD_STORAGE_PREFIX", "attachments"), "/ "),

		PreviewURLEnabled: env.Bool("SP_ATTACHMENTS_PREVIEW_URL_ENABLED", false),
		PreviewURLTTL:     env.Int("SP_ATTACHMENTS_PREVIEW_URL_TTL_SECONDS", 300),
	}
	if s.StoragePrefix == "" {
		s.StoragePrefix = "attachments"
	}
	if s.DefaultTempVis != "temp_private" && s.DefaultTempVis != "temp_public" {
		s.DefaultTempVis = "temp_private"
	}
	sizes, err := ParseImageSizes(env.String("SP_ATTACHMENTS_IMAGE_SIZES", ""))
	if err == nil {
		s.ImageSizes = sizes
	} else {
		s.ImageSizes = map[string]ImageSize{}
		s.sizesErr = err
	}
	return s
}

func lowerList(raw string) []string {
	var out []string
	for _, v := range strings.Split(raw, ",") {
		if v = strings.ToLower(strings.TrimSpace(v)); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// ParseImageSizes reads `name:WxH[:fit]` entries, comma separated; W or H may be
// left empty (`medium:800x:contain`).
func ParseImageSizes(raw string) (map[string]ImageSize, error) {
	out := map[string]ImageSize{}
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		parts := strings.Split(entry, ":")
		bad := fmt.Errorf("sp-api: SP_ATTACHMENTS_IMAGE_SIZES entry %q must look like name:WxH[:crop|contain]", entry)
		if len(parts) < 2 || len(parts) > 3 || parts[0] == "" {
			return nil, bad
		}
		w, h, ok := strings.Cut(strings.ToLower(parts[1]), "x")
		if !ok {
			return nil, bad
		}
		size := ImageSize{}
		var err error
		if w != "" {
			if size.Width, err = strconv.Atoi(w); err != nil || size.Width < 1 {
				return nil, bad
			}
		}
		if h != "" {
			if size.Height, err = strconv.Atoi(h); err != nil || size.Height < 1 {
				return nil, bad
			}
		}
		if len(parts) == 3 {
			if parts[2] != "crop" && parts[2] != "contain" {
				return nil, bad
			}
			size.Fit = parts[2]
		}
		out[parts[0]] = size
	}
	return out, nil
}

// Validate is the startup check; it names the setting, never a value.
func (s Settings) Validate() error {
	switch {
	case s.sizesErr != nil:
		return s.sizesErr
	case s.MaxUploadBytes < 1024:
		return fmt.Errorf("sp-api: SP_ATTACHMENTS_MAX_UPLOAD_KB must be at least 1")
	case s.TempLifetime < 1:
		return fmt.Errorf("sp-api: SP_ATTACHMENTS_TEMP_LIFETIME_MINUTES must be at least 1")
	case s.MaxTempTimeoutMin < 1:
		return fmt.Errorf("sp-api: SP_ATTACHMENTS_MAX_TEMP_TIMEOUT_MINUTES must be at least 1")
	case s.PresignTTL < 1:
		return fmt.Errorf("sp-api: SP_ATTACHMENTS_DIRECT_UPLOAD_PRESIGN_TTL_SECONDS must be at least 1")
	case s.PreviewURLTTL < 1:
		return fmt.Errorf("sp-api: SP_ATTACHMENTS_PREVIEW_URL_TTL_SECONDS must be at least 1")
	case s.MaxPixels < 1:
		return fmt.Errorf("sp-api: SP_ATTACHMENTS_MAX_PIXELS must be at least 1")
	case s.ReadResizeMin < 1 || s.ReadResizeMax < s.ReadResizeMin:
		return fmt.Errorf("sp-api: SP_ATTACHMENTS_READ_RESIZING_MIN/MAX must be 1 <= min <= max")
	case s.URLStrategy != "auto" && s.URLStrategy != "api" && s.URLStrategy != "temporary" && s.URLStrategy != "direct":
		return fmt.Errorf("sp-api: SP_ATTACHMENTS_URL_STRATEGY must be auto, api, temporary or direct")
	case (s.PreviewURLEnabled || s.DirectUpload) && s.AppKey == "":
		return fmt.Errorf("sp-api: APP_KEY is required to sign preview URLs and upload tokens")
	}
	return nil
}

// DiskFor is the disk a visibility lives on.
func (s Settings) DiskFor(visibility string) string {
	if IsPublicVisibility(visibility) {
		return s.DiskPublic
	}
	return s.DiskPrivate
}

// Lifetime helpers.
func (s Settings) tempLifetime() time.Duration {
	return time.Duration(max(1, s.TempLifetime)) * time.Minute
}
