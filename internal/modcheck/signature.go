package modcheck

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"cuelabs.dev/go/oci/ociregistry"
	"cuelang.org/go/mod/modregistry"
	"cuelang.org/go/mod/module"
)

// These name the form of a signature that cosign 3 writes: a Sigstore bundle,
// stored as an OCI referrer, with an in-toto statement in a DSSE envelope.
const (
	bundleType    = "application/vnd.dev.sigstore.bundle.v0.3+json"
	payloadType   = "application/vnd.in-toto+json"
	statementType = "https://in-toto.io/Statement/v1"
	predicateType = "https://sigstore.dev/cosign/sign/v1"
)

const (
	// maxMetadata bounds a manifest and a signature.
	maxMetadata = 4 << 20
	// maxSignatures bounds the signatures that verifySignature reads for one
	// module, since anyone who can write to a registry can add them.
	maxSignatures = 100
)

// bundle is a Sigstore bundle.  Encoding/json decodes the base64 fields.
type bundle struct {
	DSSEEnvelope struct {
		Payload     []byte `json:"payload"`
		PayloadType string `json:"payloadType"`
		Signatures  []struct {
			Sig []byte `json:"sig"`
		} `json:"signatures"`
	} `json:"dsseEnvelope"`
}

// statement is what a signature says.
type statement struct {
	Type          string `json:"_type"`
	PredicateType string `json:"predicateType"`
	Subject       []struct {
		Digest      map[string]string `json:"digest"`
		Annotations map[string]string `json:"annotations"`
	} `json:"subject"`
}

// verifySignature returns the key of keys that signed the manifest with the
// digest as the module mv.  The version of a CUE module is only its tag, so a
// signature that names another path or version does not count: an old module
// could pass as a newer one.
func verifySignature(ctx context.Context, loc modregistry.RegistryLocation, digest ociregistry.Digest, mv module.Version, keys []key) (key, error) {
	// other says what is wrong with a signature that does not count.
	var other error
	n := 0
	for desc, err := range loc.Registry.Referrers(ctx, loc.Repository, digest, bundleType) {
		if err != nil {
			return key{}, fmt.Errorf("could not list the signatures: %w", err)
		}
		if n++; n > maxSignatures {
			return key{}, fmt.Errorf("more than %d signatures", maxSignatures)
		}
		b, err := getBundle(ctx, loc, desc.Digest)
		if err != nil {
			other = err
			continue
		}
		k, ok := b.signer(keys)
		if !ok {
			other = fmt.Errorf("signed by a key that %s does not trust for it", KeysFile)
			continue
		}
		if err := b.names(digest, mv); err != nil {
			other = err
			continue
		}
		return k, nil
	}
	if other != nil {
		return key{}, other
	}
	return key{}, errors.New("no signature")
}

// getBundle reads the bundle in the referrer with the digest.
func getBundle(ctx context.Context, loc modregistry.RegistryLocation, digest ociregistry.Digest) (*bundle, error) {
	data, err := getManifest(ctx, loc, digest)
	if err != nil {
		return nil, fmt.Errorf("could not read a signature: %w", err)
	}
	var m ociregistry.Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("bad signature: %w", err)
	}
	if len(m.Layers) != 1 {
		return nil, fmt.Errorf("bad signature: %d layers", len(m.Layers))
	}
	data, err = getBlob(ctx, loc, m.Layers[0].Digest, maxMetadata)
	if err != nil {
		return nil, fmt.Errorf("could not read a signature: %w", err)
	}
	b := &bundle{}
	if err := json.Unmarshal(data, b); err != nil {
		return nil, fmt.Errorf("bad signature: %w", err)
	}
	return b, nil
}

// signer returns the key of keys that signed the payload.
func (b *bundle) signer(keys []key) (key, bool) {
	e := b.DSSEEnvelope
	// This is the pre-authentication encoding of DSSE.
	hash := sha256.Sum256(fmt.Appendf(nil, "DSSEv1 %d %s %d %s", len(e.PayloadType), e.PayloadType, len(e.Payload), e.Payload))
	for _, s := range e.Signatures {
		for _, k := range keys {
			if ecdsa.VerifyASN1(k.public, hash[:], s.Sig) {
				return k, true
			}
		}
	}
	return key{}, false
}

// names returns an error unless the payload names the digest and the module.
// Call it only after signer.
func (b *bundle) names(digest ociregistry.Digest, mv module.Version) error {
	var s statement
	if err := json.Unmarshal(b.DSSEEnvelope.Payload, &s); err != nil {
		return fmt.Errorf("bad signature: %w", err)
	}
	if b.DSSEEnvelope.PayloadType != payloadType || s.Type != statementType || s.PredicateType != predicateType || len(s.Subject) != 1 {
		return errors.New("the signature is not one that cosign sign writes")
	}
	subject := s.Subject[0]
	if got := "sha256:" + subject.Digest["sha256"]; got != string(digest) {
		return fmt.Errorf("the signature is for the digest %s", got)
	}
	path, version := subject.Annotations["module"], subject.Annotations["version"]
	if path != mv.Path() || version != mv.Version() {
		return fmt.Errorf("the signature is for the module %q and the version %q", path, version)
	}
	return nil
}

// digestOf returns the digest of data.
func digestOf(data []byte) ociregistry.Digest {
	return ociregistry.Digest(fmt.Sprintf("sha256:%x", sha256.Sum256(data)))
}

// getManifest reads the manifest with the digest.
func getManifest(ctx context.Context, loc modregistry.RegistryLocation, digest ociregistry.Digest) ([]byte, error) {
	r, err := loc.Registry.GetManifest(ctx, loc.Repository, digest)
	if err != nil {
		return nil, err
	}
	return readDigest(r, digest, maxMetadata)
}

// getBlob reads the blob with the digest.
func getBlob(ctx context.Context, loc modregistry.RegistryLocation, digest ociregistry.Digest, limit int64) ([]byte, error) {
	r, err := loc.Registry.GetBlob(ctx, loc.Repository, digest)
	if err != nil {
		return nil, err
	}
	return readDigest(r, digest, limit)
}

// readDigest reads r and refuses content without the digest.  The registry's
// client compares the content only with the digest that the server names.
func readDigest(r ociregistry.BlobReader, digest ociregistry.Digest, limit int64) ([]byte, error) {
	data, err := readAll(r, limit)
	if err != nil {
		return nil, err
	}
	if got := digestOf(data); got != digest {
		return nil, fmt.Errorf("want the digest %s, got %s", digest, got)
	}
	return data, nil
}

// readAll reads and closes r, and refuses more than limit bytes.
func readAll(r io.ReadCloser, limit int64) ([]byte, error) {
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("larger than %d bytes", limit)
	}
	return data, nil
}
