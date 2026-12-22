package receipt

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/i-ebraheem/go-eta"
)

// UUID is a receipt's identity: the SHA-256 of its canonical serialization with
// an empty header uuid. doc is not changed.
func UUID(doc *Document, q Quirks) (string, error) {
	d := *doc
	d.Header.UUID = ""
	body, err := d.Marshal()
	if err != nil {
		return "", err
	}
	text, err := eta.Serialize(body)
	if err != nil {
		return "", err
	}
	if q.OmitEmptyUUIDFromHash {
		text = strings.Replace(text, `"UUID"""`, "", 1)
	}
	sum := sha256.Sum256([]byte(text))
	id := hex.EncodeToString(sum[:])
	if q.UpperCaseUUID {
		id = strings.ToUpper(id)
	}
	return id, nil
}

// QR is the text of a receipt's QR code. portal is eta.Endpoints.Portal and
// total the receipt's totalAmount, printed with three decimals, and the time
// has no seconds, both as in the SDK's example.
func QR(portal, uuid string, issuedAt time.Time, total eta.Amount, rin string, q Quirks) string {
	layout := "2006-01-02T15:04Z"
	if q.QRKeepSeconds {
		layout = "2006-01-02T15:04:05Z"
	}
	sum := total.Round(3).String()
	whole, frac, _ := strings.Cut(sum, ".")
	sum = whole + "." + (frac + "000")[:3]
	return strings.TrimRight(portal, "/") + "/receipts/search/" + uuid + "/share/" + issuedAt.UTC().Format(layout) +
		"#Total:" + sum + ",IssuerRIN:" + rin
}
