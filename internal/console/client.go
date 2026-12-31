//go:build linux || darwin

package console

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
)

const (
	partBytes   = 4 << 20
	replyLimit  = 16 << 20
	requestTime = 2 * time.Minute
	api         = "/api/v1/"
)

// Client talks to one console with one key.
type Client struct {
	origin, key, agent string
	http               *http.Client
	redact             func(string) string
	// Pauses come before each further try of a request that can succeed after all.
	Pauses []time.Duration
}

// New makes a client for a console's https origin. The key goes to that origin only: a
// redirect is not followed. No roots means those of the system.
func New(origin, key, version string, roots *x509.CertPool) *Client {
	transport := &http.Transport{Proxy: nil, MaxResponseHeaderBytes: 64 << 10, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}, TLSHandshakeTimeout: 10 * time.Second, DialContext: (&net.Dialer{Timeout: 10 * time.Second}).DialContext}
	return &Client{origin: origin, key: key, agent: "operatorctl/" + version,
		http:   &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		redact: diagnostictext.Redactor([]string{key}),
		Pauses: []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}}
}

// Close ends the connections to the console.
func (c *Client) Close() { c.http.CloseIdleConnections() }

// Missing is a file that the console needs and does not have.
type Missing struct {
	Kind     string `json:"kind"`
	Digest   string `json:"sha256"`
	NeededBy string `json:"needed_by,omitempty"`
}

// RefusedFile is a file of a push that the console does not accept.
type RefusedFile struct {
	Archive int    `json:"archive"` // from 1
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Reason  string `json:"reason"`
}

// Refusal is an answer of the console other than what was asked for.
type Refusal struct {
	Status    int
	Code      string        `json:"code"`
	Message   string        `json:"message"`
	Missing   []Missing     `json:"missing"`
	Files     []RefusedFile `json:"files"`
	RequestID string        `json:"-"`
}

func (r *Refusal) Error() string {
	said := r.Message
	if said == "" {
		said = fmt.Sprintf("the console answered with status %d (%s)", r.Status, strings.ToLower(http.StatusText(r.Status)))
		if r.Status/100 == 3 {
			said += "; Operator does not follow redirects, so check console.url"
		}
	}
	if r.RequestID != "" {
		said += " (request " + r.RequestID + ")"
	}
	return said
}

func (r *Refusal) DiagnosticMessage() string { return r.Error() }

// transient is a failure after which the same request can succeed.
type transient struct {
	error
	after time.Duration // that the console asked to wait
}

// again repeats work that failed for a reason that can pass.
func (c *Client) again(ctx context.Context, work func() error) error {
	for try := 0; ; try++ {
		err := work()
		var t *transient
		if !errors.As(err, &t) {
			return err
		}
		if try == len(c.Pauses) {
			return t.error
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(max(c.Pauses[try], t.after)):
		}
	}
}

type request struct {
	method, path, media, span string
	body                      []byte
	limit                     int64 // of the reply
}

type reply struct {
	status int
	header http.Header
	body   []byte
}

// once makes a request a single time.
func (c *Client) once(ctx context.Context, r request) (reply, error) {
	limited, cancel := context.WithTimeout(ctx, requestTime)
	defer cancel()
	q, err := http.NewRequestWithContext(limited, r.method, c.origin+r.path, bytes.NewReader(r.body))
	if err != nil {
		return reply{}, err
	}
	q.Header.Set("Authorization", "Bearer "+c.key)
	q.Header.Set("User-Agent", c.agent)
	if r.media != "" {
		q.Header.Set("Content-Type", r.media)
	}
	if r.span != "" {
		q.Header.Set("Range", r.span)
	}
	res, err := c.http.Do(q)
	if err != nil {
		return reply{}, c.unreachable(ctx, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, r.limit+1))
	if err != nil {
		return reply{}, c.unreachable(ctx, err)
	}
	if res.StatusCode/100 != 2 {
		return reply{}, c.refusal(res, raw)
	}
	if int64(len(raw)) > r.limit {
		return reply{}, fmt.Errorf("the console's answer is larger than %d bytes", r.limit)
	}
	return reply{res.StatusCode, res.Header, raw}, nil
}

func (c *Client) unreachable(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var from *url.Error
	if errors.As(err, &from) {
		err = from.Err // without the address, which is said once
	}
	err = fmt.Errorf("cannot reach %s: %w", c.origin, err)
	var certificate *tls.CertificateVerificationError
	var name *net.DNSError
	if errors.As(err, &certificate) || errors.As(err, &name) && name.IsNotFound {
		return err
	}
	return &transient{error: err}
}

// refusal reads why the console did not do what it was asked.
func (c *Client) refusal(res *http.Response, raw []byte) error {
	var said struct{ Error Refusal }
	_ = json.Unmarshal(raw, &said) // Without a message, the status says what there is to say.
	r := &said.Error
	r.Status, r.RequestID = res.StatusCode, c.text(res.Header.Get("X-Request-Id"), 128)
	r.Message = c.text(r.Message, 16<<10)
	for i := range r.Missing {
		m := &r.Missing[i]
		m.Kind, m.Digest, m.NeededBy = c.text(m.Kind, 128), c.text(m.Digest, 128), c.text(m.NeededBy, 128)
	}
	for i := range r.Files {
		f := &r.Files[i]
		f.Kind, f.Name, f.Reason = c.text(f.Kind, 128), c.text(f.Name, 256), c.text(f.Reason, 16<<10)
	}
	if res.StatusCode/100 != 5 && res.StatusCode != http.StatusTooManyRequests {
		return r
	}
	seconds, _ := strconv.Atoi(res.Header.Get("Retry-After"))
	return &transient{r, time.Duration(min(max(seconds, 0), 60)) * time.Second}
}

// text makes something that the console said safe to show.
func (c *Client) text(said string, limit int) string {
	if said == "" {
		return ""
	}
	shown, omitted := diagnostictext.Select(said, limit, c.redact)
	if omitted != "" {
		shown += "[" + omitted + "]"
	}
	return shown
}

func (c *Client) send(ctx context.Context, r request) (answer reply, err error) {
	err = c.again(ctx, func() error {
		answer, err = c.once(ctx, r)
		return err
	})
	return answer, err
}

// Archive is one file, packed and ready to send.
type Archive struct {
	Item *Item
	Data []byte
}

// Pack packs each file into an archive of its own.
func Pack(ctx context.Context, items []*Item) ([]Archive, error) {
	out, total := []Archive{}, 0
	for _, i := range items {
		var data bounded
		data.left = archiveLimit - total
		if err := i.pack(ctx, &data); err != nil {
			return nil, fmt.Errorf("cannot pack %s: %w", i.Path, err)
		}
		total += data.Len()
		out = append(out, Archive{i, data.Bytes()})
	}
	return out, nil
}

type bounded struct {
	bytes.Buffer
	left int
}

func (b *bounded) Write(p []byte) (int, error) {
	if b.Len()+len(p) > b.left {
		return 0, fmt.Errorf("the files come to more than %d MiB compressed, the most that one push can hold; send fewer at a time", archiveLimit>>20)
	}
	return b.Buffer.Write(p)
}

// Stored is a file that the console has.
type Stored struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Collection string `json:"collection,omitempty"`
	Name       string `json:"name,omitempty"`
	Version    int    `json:"version"`
	Added      bool   `json:"added"`
	Page       string `json:"page"`
}

type pushed struct {
	Upload      string `json:"upload"`
	Parts       int    `json:"parts"`
	Digest      string `json:"sha256"`
	Environment string `json:"environment_digest,omitempty"`
	Name        string `json:"name,omitempty"`
}

// Push stores all of the archives or none of them. Sending the same again adds nothing,
// so after a failure that can pass it starts from the first part: the console may have
// stored everything and removed the parts before the connection was lost.
func (c *Client) Push(ctx context.Context, collection, testing string, archives []Archive) ([]Stored, error) {
	push := struct {
		Collection string   `json:"collection,omitempty"`
		Testing    string   `json:"testing,omitempty"`
		Archives   []pushed `json:"archives"`
	}{collection, testing, []pushed{}}
	for _, a := range archives {
		id := make([]byte, 16)
		if _, err := rand.Read(id); err != nil {
			return nil, err
		}
		one := pushed{Upload: hex.EncodeToString(id), Parts: (len(a.Data) + partBytes - 1) / partBytes, Digest: contracts.RawDigest(a.Data), Name: a.Item.Name}
		if a.Item.Kind.ID == Blueprint {
			one.Environment = a.Item.Environment
		}
		push.Archives = append(push.Archives, one)
	}
	body, err := json.Marshal(push)
	if err != nil {
		return nil, err
	}
	var answer reply
	err = c.again(ctx, func() error {
		for n, a := range archives {
			for part := range push.Archives[n].Parts {
				from := part * partBytes
				if _, err := c.send(ctx, request{method: http.MethodPut, path: fmt.Sprintf("%suploads/%s/%d", api, push.Archives[n].Upload, part+1), media: "application/octet-stream", body: a.Data[from:min(from+partBytes, len(a.Data))], limit: replyLimit}); err != nil {
					return err
				}
			}
		}
		var err error
		answer, err = c.once(ctx, request{method: http.MethodPost, path: api + "pushes", media: "application/json", body: body, limit: replyLimit})
		return err
	})
	if err != nil {
		return nil, err
	}
	var out struct {
		Files []Stored `json:"files"`
	}
	if err = json.Unmarshal(answer.body, &out); err != nil || len(out.Files) != len(archives) {
		return nil, errors.Join(errors.New("the console answered the push, but not with the files it stored; sending them again is safe"), err)
	}
	return out.Files, nil
}

// File is a file in the console.
type File struct {
	ID         string   `json:"id"`
	Kind       string   `json:"kind"`
	Collection string   `json:"collection"`
	Name       string   `json:"name"`
	Version    int      `json:"version"`
	Testing    []string `json:"testing"`
	Digest     string   `json:"sha256"`
	Size       int64    `json:"size_bytes"`
	Campaign   string   `json:"campaign_id"`
	Content    string   `json:"content"`
}

// Listing is what a question to the console finds.
type Listing struct {
	Files []File `json:"files"`
	// NotPermitted are the kinds that the key may not read.
	NotPermitted []string `json:"not_permitted"`
	// Deleted are files that a test used and that are no longer there.
	Deleted []Missing `json:"deleted"`
	Next    string    `json:"next"`
}

// Collection lists the latest file of each kind in a collection, or with a campaign ID
// exactly what that test used.
func (c *Client) Collection(ctx context.Context, name, campaign string) (Listing, error) {
	path := api + "collections/" + url.PathEscape(name)
	if campaign != "" {
		path += "?" + url.Values{"test": {campaign}}.Encode()
	}
	return c.list(ctx, path)
}

// Search lists the files of one kind, in a collection or by their own name. Without a
// version it lists the latest.
func (c *Client) Search(ctx context.Context, kind, collection, name string, version int) (Listing, error) {
	q := url.Values{"kind": {kind}}
	if collection != "" {
		q.Set("collection", collection)
	}
	if name != "" {
		q.Set("name", name)
	}
	if version > 0 {
		q.Set("version", strconv.Itoa(version))
	}
	return c.list(ctx, api+"files?"+q.Encode())
}

func (c *Client) list(ctx context.Context, path string) (Listing, error) {
	var all Listing
	for pages := 0; path != ""; pages++ {
		if pages == 100 || !strings.HasPrefix(path, api) {
			return all, errors.New("the console's list does not end")
		}
		answer, err := c.send(ctx, request{method: http.MethodGet, path: path, limit: replyLimit})
		if err != nil {
			return all, err
		}
		var page Listing
		if err = json.Unmarshal(answer.body, &page); err != nil {
			return all, fmt.Errorf("the console's list cannot be read: %w", err)
		}
		all.Files = append(all.Files, page.Files...)
		all.NotPermitted = append(all.NotPermitted, page.NotPermitted...)
		all.Deleted = append(all.Deleted, page.Deleted...)
		path = page.Next
	}
	return all, nil
}

// Fetch puts a file and what belongs to it into an empty folder, exactly as it was sent,
// and checks it against the console's digest. It returns the name of the main file.
func (c *Client) Fetch(ctx context.Context, f File, folder string) (string, error) {
	kind, ok := KindOf(f.Kind)
	if !ok {
		return "", fmt.Errorf("this Operator does not know the kind %q", f.Kind)
	}
	if !strings.HasPrefix(f.Content, api) || f.Size < 1 || f.Size > archiveLimit {
		return "", fmt.Errorf("the console does not say how to fetch %s", f.ID)
	}
	data := make([]byte, 0, f.Size)
	for from := int64(0); from < f.Size; from = int64(len(data)) {
		to := min(from+partBytes, f.Size)
		answer, err := c.send(ctx, request{method: http.MethodGet, path: f.Content, span: fmt.Sprintf("bytes=%d-%d", from, to-1), limit: partBytes})
		if err != nil {
			return "", err
		}
		whole := answer.status == http.StatusOK && from == 0 && int64(len(answer.body)) == f.Size
		if !whole && (answer.header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", from, to-1, f.Size) || int64(len(answer.body)) != to-from) {
			return "", fmt.Errorf("the console did not send the part of %s that it was asked for", f.ID)
		}
		data = append(data, answer.body...)
	}
	if err := unpack(ctx, data, folder); err != nil {
		return "", fmt.Errorf("the archive of %s cannot be used: %w", f.ID, err)
	}
	main, err := mainFile(kind, folder)
	if err != nil {
		return "", fmt.Errorf("the archive of %s cannot be used: %w", f.ID, err)
	}
	if got, err := fingerprint(kind, folder, main); err != nil || got != f.Digest {
		return "", errors.Join(fmt.Errorf("%s is not what the console says it is: its digest is %s, not %s", f.ID, got, f.Digest), err)
	}
	if kind.ID == Profile {
		// Operator loads a target profile only from a private file, and one that was
		// written in the console is not one. Its mode means nothing else.
		return main, os.Chmod(filepath.Join(folder, main), 0600)
	}
	return main, nil
}

// mainFile finds the document that an archive is about. A manifest's name holds its
// digest, and it is the only document of its archive.
func mainFile(kind Kind, folder string) (string, error) {
	name := kind.File
	if name == "" {
		names := []string{}
		if err := walk(folder, func(_ *os.Root, n string, _ fs.FileInfo) error {
			if n != receiptFile {
				names = append(names, n)
			}
			return nil
		}); err != nil {
			return "", err
		}
		name = cmp.Or(strings.Join(names, ", "), "nothing")
	}
	if _, _, err := readFile(filepath.Join(folder, name)); err != nil {
		return "", err
	}
	return name, nil
}
