package driveapi

import (
	"context"
	"encoding/hex"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	blobType     = "application/octet-stream"
	folderType   = "application/vnd.google-apps.folder"
	blobMarker   = "blob-v1"
	folderMarker = "folder-v1"
	fields       = "id,name,parents,mimeType,appProperties,ownedByMe,isAppAuthorized,shared,trashed,driveId,sha256Checksum,size,createdTime"
)

// Object describes one verified ciphertext blob.
type Object struct {
	ID, Name, SHA256 string
	Size             int64
	Created          time.Time
}

// Quota returns bytes used across the account's services. A missing Drive
// limit means unlimited storage and is returned as zero.
func (c *Client) Quota(ctx context.Context) (limit, used int64, err error) {
	var a struct {
		StorageQuota struct {
			Limit *string
			Usage string
		}
	}
	if err = c.json(ctx, "GET", apiURL+"/about?fields=storageQuota(limit,usage)", nil, &a); err != nil {
		return 0, 0, err
	}
	used, err = strconv.ParseInt(a.StorageQuota.Usage, 10, 64)
	if err != nil || used < 0 {
		return 0, 0, errResponse
	}
	if p := a.StorageQuota.Limit; p != nil {
		limit, err = strconv.ParseInt(*p, 10, 64)
		if err != nil || limit <= 0 {
			return 0, 0, errResponse
		}
	}
	return limit, used, nil
}

func validID(id string) bool {
	if len(id) == 0 || len(id) > 100 || id == "root" || id == "generateIds" {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}
func validName(name string) bool {
	return strings.TrimSpace(name) != "" && len(name) <= 1024 && utf8.ValidString(name) && strings.IndexFunc(name, unicode.IsControl) < 0
}

// GenerateID reserves a Drive file ID for an idempotent Put.
func (c *Client) GenerateID(ctx context.Context) (string, error) {
	var ids struct{ IDs []string }
	if err := c.json(ctx, "GET", apiURL+"/files/generateIds?count=1&space=drive&type=files", nil, &ids); err != nil {
		return "", err
	}
	if len(ids.IDs) != 1 || !validID(ids.IDs[0]) {
		return "", errResponse
	}
	return ids.IDs[0], nil
}

type metadata struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Parents       []string          `json:"parents"`
	MimeType      string            `json:"mimeType"`
	AppProperties map[string]string `json:"appProperties"`
}
type file struct {
	metadata
	Size, SHA256Checksum, CreatedTime, DriveID string
	OwnedByMe, IsAppAuthorized                 bool
	Shared, Trashed                            *bool
}

func createInfo(id, parent, name, sha string) metadata {
	m := metadata{
		ID: id, Name: name, Parents: []string{parent}, MimeType: folderType,
		AppProperties: map[string]string{"harmony": folderMarker, "harmonyId": id, "harmonyParent": parent},
	}
	if sha != "" {
		m.MimeType = blobType
		m.AppProperties["harmony"] = blobMarker
		m.AppProperties["harmonySHA256"] = sha
	}
	return m
}

// A drive.file grant can also include items the user opened with an app.
// Check private app metadata bound to this exact ID, even for known IDs.
// Clones, shortcuts, shared items and files in shared drives are excluded.
func (f file) private(marker string) bool {
	wantType := blobType
	if marker == folderMarker {
		wantType = folderType
	}
	parent := f.AppProperties["harmonyParent"]
	if !(marker == folderMarker && parent == "root") && !validID(parent) {
		return false
	}
	return validID(f.ID) && f.MimeType == wantType && f.AppProperties["harmony"] == marker &&
		f.AppProperties["harmonyId"] == f.ID && f.OwnedByMe && f.IsAppAuthorized && f.DriveID == "" &&
		f.Shared != nil && !*f.Shared && f.Trashed != nil && !*f.Trashed && f.in(parent) &&
		(f.Parents[0] == "root" || validID(f.Parents[0]))
}
func (f file) in(parent string) bool {
	// My Drive returns its concrete folder ID for the 'root' alias.
	return f.AppProperties["harmonyParent"] == parent && len(f.Parents) == 1 && (parent == "root" || f.Parents[0] == parent)
}

func (f file) blob() (Object, error) {
	if !f.private(blobMarker) {
		return Object{}, errUnsafe
	}
	size, err := strconv.ParseInt(f.Size, 10, 64)
	if err != nil || size <= 0 {
		return Object{}, errIntegrity
	}
	digest := strings.ToLower(f.SHA256Checksum)
	if _, err := hex.DecodeString(digest); err != nil || len(digest) != 64 || digest != f.AppProperties["harmonySHA256"] {
		return Object{}, errIntegrity
	}
	created, err := time.Parse(time.RFC3339Nano, f.CreatedTime)
	if err != nil || created.IsZero() {
		return Object{}, errResponse
	}
	return Object{f.ID, f.Name, digest, size, created.UTC()}, nil
}

func (c *Client) lookup(ctx context.Context, id string) (file, error) {
	if !validID(id) {
		return file{}, errInvalid
	}
	var f file
	err := c.json(ctx, "GET", apiURL+"/files/"+id+"?fields="+fields, nil, &f)
	if err == nil && f.ID != id {
		return file{}, errResponse
	}
	return f, err
}
func (c *Client) checkFolder(ctx context.Context, id string) error {
	f, err := c.lookup(ctx, id)
	if err != nil {
		return err
	}
	if !f.private(folderMarker) {
		return errUnsafe
	}
	return nil
}

// Stat checks the provider's checksum against the private digest attached
// at creation. It never downloads the ciphertext.
func (c *Client) Stat(ctx context.Context, id string) (int64, string, error) {
	f, err := c.lookup(ctx, id)
	if err != nil {
		return 0, "", err
	}
	o, err := f.blob()
	return o.Size, o.SHA256, err
}

// Delete permanently removes a verified ciphertext object by ID. This
// operation is idempotent and never deletes or traverses folders.
func (c *Client) Delete(ctx context.Context, id string) error {
	_, _, err := c.Stat(ctx, id)
	if err == nil {
		err = c.json(ctx, "DELETE", apiURL+"/files/"+id, nil, nil)
	}
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

func (c *Client) scan(ctx context.Context, parent, marker, name string, visit func(file) error) error {
	query := "'" + parent + "' in parents and trashed=false and appProperties has { key='harmony' and value='" + marker + "' }"
	if name != "" {
		quote := strings.NewReplacer("\\", "\\\\", "'", "\\'").Replace(name)
		query += " and mimeType='" + folderType + "' and name='" + quote + "'"
	}
	params := url.Values{"spaces": {"drive"}, "corpora": {"user"}, "q": {query}, "pageSize": {"100"},
		"fields": {"nextPageToken,incompleteSearch,files(" + fields + ")"}}
	seen := map[string]bool{}
	for {
		var page struct {
			Files            []file
			NextPageToken    string
			IncompleteSearch bool
		}
		err := c.json(ctx, "GET", apiURL+"/files?"+params.Encode(), nil, &page)
		if err != nil {
			return err
		}
		if page.IncompleteSearch {
			return errResponse
		}
		for _, f := range page.Files {
			if !f.private(marker) || !f.in(parent) || (name != "" && f.Name != name) {
				continue
			}
			if err := visit(f); err != nil {
				return err
			}
		}
		next := page.NextPageToken
		if next == "" {
			return nil
		}
		if seen[next] || len(next) > 8192 {
			return errResponse
		}
		seen[next] = true
		params.Set("pageToken", next)
	}
}

// Folder locates or creates a private Harmony folder. An empty parent or
// "root" selects My Drive. All other parents must themselves be private
// Harmony folders. Folder creation is serialized within this client.
func (c *Client) Folder(ctx context.Context, parent, name string) (string, error) {
	if !validName(name) {
		return "", errInvalid
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case c.folders <- struct{}{}:
	}
	defer func() { <-c.folders }()
	if parent == "" {
		parent = "root"
	}
	if parent != "root" {
		if err := c.checkFolder(ctx, parent); err != nil {
			return "", err
		}
	}
	var found string
	err := c.scan(ctx, parent, folderMarker, name, func(f file) error {
		if found != "" && found != f.ID {
			return errors.New("drive: ambiguous Harmony folder")
		}
		found = f.ID
		return nil
	})
	if err != nil {
		return "", err
	}
	if found != "" {
		return found, nil
	}
	id, err := c.GenerateID(ctx)
	if err != nil {
		return "", err
	}
	err = c.json(ctx, "POST", apiURL+"/files?fields=id", createInfo(id, parent, name, ""), nil)
	if err != nil && err != errConflict {
		return "", err
	}
	f, err := c.lookup(ctx, id)
	if err != nil {
		return "", err
	}
	if !f.private(folderMarker) || !f.in(parent) || f.Name != name {
		return "", errUnsafe
	}
	return id, nil
}

// List returns only direct, private Harmony blobs from the given folder.
// No partial result is returned if any page failed or was incomplete.
func (c *Client) List(ctx context.Context, parent string) ([]Object, error) {
	if err := c.checkFolder(ctx, parent); err != nil {
		return nil, err
	}
	objects := []Object{}
	seen := make(map[string]bool)
	err := c.scan(ctx, parent, blobMarker, "", func(f file) error {
		o, err := f.blob()
		if err != nil {
			return err
		}
		if !seen[o.ID] {
			objects = append(objects, o)
			seen[o.ID] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return objects, nil
}
