package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// command runs the command, and gives its exit code and what it wrote.
func command(args ...string) (code int, out, errors string) {
	var o, e bytes.Buffer
	code = run(args, &o, &e)
	return code, o.String(), e.String()
}

func TestToolSaysWhatIsWrong(t *testing.T) {
	folder := t.TempDir()
	empty := filepath.Join(folder, "empty")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(folder, "bad.asn")
	if err := os.WriteFile(bad, []byte("M DEFINITIONS ::= BEGIN A ::= END"), 0o644); err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(folder, "good.asn")
	if err := os.WriteFile(good, []byte("M DEFINITIONS ::= BEGIN A ::= INTEGER END"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(folder, "out")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"make"}, "Unknown command: make."},
		{[]string{"generate", good, "--out", out, "--fast"}, "Unknown option: --fast."},
		{[]string{"generate", good, "--out"}, "--out needs a value."},
		{[]string{"generate", "--out", out}, "No modules given."},
		{[]string{"generate", good}, "--out is needed"},
		{[]string{"generate", filepath.Join(folder, "nothing.asn"), "--out", out}, "nothing.asn: not found."},
		{[]string{"generate", empty, "--out", out}, "no .asn or .asn1 files."},
		{[]string{"generate", bad, "--out", out}, "error: "},
		{[]string{"generate", good, "--out", out, "--package", "my-types"}, "my-types can't be the name of a Go package."},
		{[]string{"generate", good, "--out", out, "--package", "main"}, "main can't be the name of a Go package."},
	} {
		code, said, errors := command(c.args...)
		if code != 1 || said != "" || !strings.Contains(errors, c.want) {
			t.Errorf("%v: exit %d, said %q, errors %q", c.args, code, said, errors)
		}
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("the folder was created for a command that was refused")
	}
	for _, args := range [][]string{nil, {"--help"}, {"generate", "-h"}} {
		if code, said, errors := command(args...); code != 0 || !strings.HasPrefix(said, "Usage: miniber generate") || errors != "" {
			t.Errorf("%v: exit %d, said %q, errors %q", args, code, said, errors)
		}
	}

	// The package takes the name of the folder; a folder stands for its modules.
	target := filepath.Join(folder, "My Types-2")
	code, said, errors := command("generate", folder, "--out", target, "--int64", "--import", "example.com/miniber")
	if code != 1 || !strings.Contains(errors, "error: ") {
		t.Fatalf("the folder has a module with errors: exit %d, %q", code, errors)
	}
	if err := os.Remove(bad); err != nil {
		t.Fatal(err)
	}
	code, said, errors = command("generate", folder, "--out", target, "--int64", "--import", "example.com/miniber")
	if code != 0 || said != "2 files written in "+target+".\n" || errors != "" {
		t.Fatalf("exit %d, said %q, errors %q", code, said, errors)
	}
	text, err := os.ReadFile(filepath.Join(target, "m_asn1.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"package mytypes2\n", `miniber "example.com/miniber"`, "type A = int64\n", `miniber.NewLazyCodec[A](Schema, "M.A")`} {
		if !strings.Contains(string(text), want) {
			t.Errorf("%q is not in:\n%s", want, text)
		}
	}
	if packageName("2024") != "asn1types" || packageName("X.509 v3") != "x509v3" {
		t.Error("names of packages")
	}
}

const generatedTest = `package all

import (
	"bytes"
	"os"
	"testing"

	miniber "github.com/spallaro/miniber-go/v4"
)

func read(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(os.Getenv("MINIBER_TESTDATA") + "/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCertificate(t *testing.T) {
	data := read(t, "SelfSigned.cer")
	certificate, err := PKIX1Explicit2009CertificateCodec.Decode(data, miniber.RequireDER|miniber.CheckConstraints)
	if err != nil {
		t.Fatal(err)
	}
	tbs := certificate.ToBeSigned
	if tbs.Version == nil || tbs.SerialNumber == nil || tbs.SerialNumber.Sign() <= 0 || tbs.Validity.NotBefore.UtcTime == nil ||
		tbs.Issuer.RdnSequence == nil || len(tbs.Issuer.RdnSequence) == 0 || certificate.Signature.Len() == 0 {
		t.Fatalf("decoded %+v", certificate)
	}
	again, err := PKIX1Explicit2009CertificateCodec.Encode(certificate, miniber.DER)
	if err != nil || !bytes.Equal(again, data) {
		t.Fatalf("the certificate is not encoded as it was: %v", err)
	}
	old, err := PKIX1Explicit88CertificateCodec.Decode(data, 0)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := PKIX1Explicit88CertificateCodec.Encode(old, miniber.DER); err != nil || !bytes.Equal(again, data) {
		t.Fatalf("the certificate of the 1988 module is not encoded as it was: %v", err)
	}
	json, err := PKIX1Explicit2009CertificateCodec.ToJSON(certificate, false)
	if err != nil {
		t.Fatal(err)
	}
	back, err := PKIX1Explicit2009CertificateCodec.FromJSON(json, 0)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := PKIX1Explicit2009CertificateCodec.Encode(back, miniber.DER); err != nil || !bytes.Equal(again, data) {
		t.Fatalf("the certificate read from JSON is not encoded as it was: %v", err)
	}
}

func TestSignedData(t *testing.T) {
	data := read(t, "SignedCms.der")
	for _, decode := range []func() ([]byte, error){
		func() ([]byte, error) {
			info, err := CryptographicMessageSyntax2010ContentInfoCodec.Decode(data, 0)
			if err != nil {
				return nil, err
			}
			return CryptographicMessageSyntax2010ContentInfoCodec.Encode(info, miniber.BER)
		},
		func() ([]byte, error) {
			info, err := CryptographicMessageSyntax2004ContentInfoCodec.Decode(data, 0)
			if err != nil {
				return nil, err
			}
			return CryptographicMessageSyntax2004ContentInfoCodec.Encode(info, miniber.BER)
		},
	} {
		again, err := decode()
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(again, data) {
			t.Fatal("the message is not encoded as it was")
		}
	}
}
`

// The generated Go for all the modules of the tests compiles, and decodes and encodes real data.
// It needs the go command, and takes some time: not with -short.
func TestGeneratedCodeCompilesAndWorks(t *testing.T) {
	if testing.Short() {
		t.Skip("not with -short")
	}
	goCommand, err := exec.LookPath("go")
	if err != nil {
		t.Skip("the go command is not there")
	}
	library, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	testdata := filepath.Join(library, "testdata")
	modules := filepath.Join(testdata, "Asn1Modules")
	work := t.TempDir()

	for _, variant := range []struct {
		folder string
		extra  []string
	}{{"all", nil}, {"all64", []string{"--int64"}}} {
		target := filepath.Join(work, variant.folder)
		args := append([]string{
			"generate", modules, filepath.Join(modules, "Rfc5911"), filepath.Join(modules, "Rfc5912"), filepath.Join(modules, "Rfc6268"),
			filepath.Join(modules, "Rfc5083"), filepath.Join(testdata, "TestModules"), "--out", target, "--package", "all",
		}, variant.extra...)
		code, said, errors := command(args...)
		if code != 0 || said != "45 files written in "+target+".\n" {
			t.Fatalf("exit %d, said %q, errors %q", code, said, errors)
		}
		for _, line := range strings.Split(strings.TrimSpace(errors), "\n") {
			if !strings.HasPrefix(line, "warning: ") || !strings.Contains(line, "Module PKIXAttributeCertificate is not given") {
				t.Errorf("a warning that is not expected: %s", line)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(work, "all", "all_test.go"), []byte(generatedTest), 0o644); err != nil {
		t.Fatal(err)
	}
	module := "module generated\n\ngo 1.23\n\nrequire github.com/spallaro/miniber-go/v4 v4.0.0\n\nreplace github.com/spallaro/miniber-go/v4 => " +
		filepath.ToSlash(library) + "\n"
	if err := os.WriteFile(filepath.Join(work, "go.mod"), []byte(module), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"vet", "./..."}, {"test", "-count=1", "./..."}} {
		run := exec.Command(goCommand, args...)
		run.Dir = work
		run.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOWORK=off", "GOPROXY=off", "MINIBER_TESTDATA="+filepath.ToSlash(testdata))
		if output, err := run.CombinedOutput(); err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, output)
		}
	}
	for _, folder := range []string{"all", "all64"} {
		run := exec.Command("gofmt", "-l", filepath.Join(work, folder))
		if output, err := run.CombinedOutput(); err == nil && len(bytes.TrimSpace(output)) > 0 {
			t.Errorf("files that are not as gofmt writes them:\n%s", output)
		}
	}
}
