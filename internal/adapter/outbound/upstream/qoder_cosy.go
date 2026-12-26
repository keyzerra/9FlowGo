package upstream

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	builtin "github.com/keyzerra/9FlowGo/internal/adapter/outbound/catalog"
)

// Port of 9router open-sse/shared/qoder/{constants,cosy,encoding}.js.
//
// SECURITY: MD5 and the 1024-bit RSA key are what Qoder's protocol demands;
// they protect nothing here beyond TLS. The headers identify the caller as
// the official client.

const (
	qoderVersion    = "1.0.0"
	qoderClientType = "5"
	qoderChatPath   = "/algo/api/v2/service/pro/sse/agent_chat_generation"
)

type qoderSite struct{ chat, jobChat, openAPI string }

// qoderSites holds the hosts of each region. On intl, job tokens (jt-…) are
// only accepted by api2.
var qoderSites = map[string]qoderSite{
	builtin.QoderIntl: {"https://api3.qoder.sh", "https://api2.qoder.sh", "https://openapi.qoder.sh"},
	builtin.QoderCN:   {"https://gateway.qoder.com.cn", "https://gateway.qoder.com.cn", "https://openapi.qoder.com.cn"},
}

var qoderKey = func() *rsa.PublicKey {
	block, _ := pem.Decode([]byte(`-----BEGIN PUBLIC KEY-----
MIGfMA0GCSqGSIb3DQEBAQUAA4GNADCBiQKBgQDA8iMH5c02LilrsERw9t6Pv5Nc
4k6Pz1EaDicBMpdpxKduSZu5OANqUq8er4GM95omAGIOPOh+Nx0spthYA2BqGz+l
6HRkPJ7S236FZz73In/KVuLnwI8JJ2CbuJap8kvheCCZpmAWpb/cPx/3Vr/J6I17
XcW+ML9FoCI6AOvOzwIDAQAB
-----END PUBLIC KEY-----`))
	k, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		panic(err)
	}
	return k.(*rsa.PublicKey)
}()

// qoderCreds is a connection in the form requests are signed with.
type qoderCreds struct {
	site                                 qoderSite
	userID, token, name, email, deviceID string
}

func (c qoderCreds) base() string {
	if strings.HasPrefix(c.token, "jt-") {
		return c.site.jobChat
	}
	return c.site.chat
}

// stable gives connections without a stored machine id one derived from the
// user: a new device would rejoin the back of the model queue every time.
func (c qoderCreds) stable() qoderCreds {
	if c.deviceID == "" {
		sum := sha256.Sum256([]byte("qoder-machine\x00" + c.userID))
		h := hex.EncodeToString(sum[:])
		c.deviceID = h[:8] + "-" + h[8:12] + "-5" + h[13:16] + "-a" + h[17:20] + "-" + h[20:32]
	}
	return c
}

func md5Hex(b []byte) string { s := md5.Sum(b); return hex.EncodeToString(s[:]) }

// marshalRaw is JSON.stringify: json.Marshal without HTML escaping.
func marshalRaw(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return nil
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

func qoderSignature(payload, cosyKey, timestamp string, body []byte, path string) string {
	return md5Hex([]byte(payload + "\n" + cosyKey + "\n" + timestamp + "\n" + string(body) + "\n" + path))
}

func qoderAES(plain []byte, key string) (string, error) {
	block, err := aes.NewCipher([]byte(key))
	if err != nil {
		return "", err
	}
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	out := append(bytes.Clone(plain), bytes.Repeat([]byte{byte(pad)}, pad)...)
	cipher.NewCBCEncrypter(block, []byte(key)).CryptBlocks(out, out)
	return base64.StdEncoding.EncodeToString(out), nil
}

// qoderSign adds the COSY headers for body to h. signed is the text the
// signature covers; it differs from body for image uploads only.
func qoderSign(h http.Header, body, signed []byte, rawURL string, c qoderCreds, now time.Time) error {
	if c.userID == "" {
		return errors.New("cosy: user id is empty")
	}
	if c.token == "" {
		return errors.New("cosy: auth token is empty")
	}
	aesKey := copilotRequestID()[:16]
	info, err := qoderAES(marshalRaw(struct {
		UID   string `json:"uid"`
		Token string `json:"security_oauth_token"`
		Name  string `json:"name"`
		AID   string `json:"aid"`
		Email string `json:"email"`
	}{c.userID, c.token, c.name, "", c.email}), aesKey)
	if err != nil {
		return err
	}
	wrapped, err := rsa.EncryptPKCS1v15(rand.Reader, qoderKey, []byte(aesKey))
	if err != nil {
		return err
	}
	cosyKey := base64.StdEncoding.EncodeToString(wrapped)
	payload := base64.StdEncoding.EncodeToString(marshalRaw(struct {
		Version     string `json:"version"`
		RequestID   string `json:"requestId"`
		Info        string `json:"info"`
		CosyVersion string `json:"cosyVersion"`
		IDEVersion  string `json:"ideVersion"`
	}{"v1", copilotRequestID(), info, qoderVersion, ""}))
	path := ""
	if u, err := url.Parse(rawURL); err == nil {
		path = strings.TrimPrefix(u.Path, "/algo")
	}
	ts := strconv.FormatInt(now.Unix(), 10)
	device := firstNonEmpty(c.deviceID, copilotRequestID())
	for k, v := range map[string]string{
		"Authorization":          "Bearer COSY." + payload + "." + qoderSignature(payload, cosyKey, ts, signed, path),
		"Cosy-Key":               cosyKey,
		"Cosy-User":              c.userID,
		"Cosy-Date":              ts,
		"Cosy-Version":           qoderVersion,
		"Cosy-Machineid":         device,
		"Cosy-Machinetoken":      device,
		"Cosy-Machinetype":       "5",
		"Cosy-Machineos":         "x86_64_windows",
		"Cosy-Clienttype":        qoderClientType,
		"Cosy-Clientip":          "127.0.0.1",
		"Cosy-Bodyhash":          md5Hex(body),
		"Cosy-Bodylength":        strconv.Itoa(len(body)),
		"Cosy-Sigpath":           path,
		"Cosy-Data-Policy":       "disagree",
		"Cosy-Organization-Id":   "",
		"Cosy-Organization-Tags": "",
		"Login-Version":          "v2",
		"X-Request-Id":           copilotRequestID(),
		// gzip fails the signature check of Qoder's CDN.
		"Accept-Encoding": "identity",
	} {
		h.Set(k, v)
	}
	return nil
}

const (
	qoderStd    = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/="
	qoderCustom = "_doRTgHZBKcGVjlvpC,@aFSx#DPuNJme&i*MzLOEn)sUrthbf%Y^w.(kIQyXqWA!$"
)

// qoderEncode is the body encoding of the official client (Encode=1): base64
// with its thirds reordered and a substituted alphabet. It is no encryption.
func qoderEncode(plain []byte) []byte {
	std := base64.StdEncoding.EncodeToString(plain)
	a := len(std) / 3
	out := []byte(std[len(std)-a:] + std[a:len(std)-a] + std[:a])
	for i, c := range out {
		out[i] = qoderCustom[strings.IndexByte(qoderStd, c)]
	}
	return out
}

// qoderHash is the short stable id of session and record ids.
func qoderHash(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return fmt.Sprintf("%x", sum[:8])
}
