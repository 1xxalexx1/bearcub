package agentconfig

import (
	"testing"
)

const magicSecret = "sk-proj-0123456789abcdefSECRET"

// A file with a binary extension and real binary magic is copied when its
// printable runs are clean, even with NUL bytes between them.
func TestBinaryMagicCleanBlobImported(t *testing.T) {
	png := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89"
	files := map[string]string{"SKILL.md": secSkillMD, "assets/logo.png": png}
	s := one(t, tierImporter(t, files), "claude")
	if got := skillFiles(s)["assets/logo.png"]; string(got) != png {
		t.Errorf("clean PNG not imported byte-exact: %v", s.Warnings)
	}
}

// Text under a binary extension without the magic is scanned like any text: a
// token in logo.png is refused, with or without NUL bytes around it.
func TestBinaryExtensionWithoutMagicTextIsScanned(t *testing.T) {
	bodies := map[string]string{
		"logo.png":  "API_KEY " + magicSecret + "\n",
		"helper.so": "\x00\x00" + magicSecret + "\x00",
		"blob.wasm": "\x01\x02" + pemBody,
	}
	files := map[string]string{"SKILL.md": secSkillMD}
	for n, b := range bodies {
		files["assets/"+n] = b
	}
	s := one(t, tierImporter(t, files), "claude")
	got := skillFiles(s)
	for n := range bodies {
		if _, ok := got["assets/"+n]; ok {
			t.Errorf("%s with secret text and no magic was imported", n)
		}
	}
}

// Each binary magic is checked by its printable runs: a token inside a real
// blob is refused, and the magic does not hide it.
func TestBinaryMagicBlobSecretRefused(t *testing.T) {
	magics := map[string]string{
		"img.png":    "\x89PNG\r\n\x1a\n",
		"photo.jpg":  "\xff\xd8\xff\xe0",
		"anim.gif":   "GIF89a",
		"tex.webp":   "RIFF\x00\x00\x00\x00WEBPVP8 ",
		"doc.pdf":    "%PDF-1.7\n",
		"bundle.zip": "PK\x03\x04",
		"x.gz":       "\x1f\x8b\x08",
		"helper.so":  "\x7fELF\x02\x01\x01",
		"mach.dylib": "\xcf\xfa\xed\xfe\x07\x00",
		"app.exe":    "MZ\x90\x00",
		"mod.wasm":   "\x00asm\x01\x00\x00\x00",
		"f.woff":     "wOFF\x00\x01",
		"f.woff2":    "wOF2\x00\x01",
		"f.ttf":      "\x00\x01\x00\x00\x00",
		"f.otf":      "OTTO\x00",
		"fav.ico":    "\x00\x00\x01\x00\x01",
	}
	for n, m := range magics {
		t.Run(n, func(t *testing.T) {
			bin := m + "\x00\x00\x00\x13tEXt\x00" + magicSecret + "\x00\x00"
			s := one(t, tierImporter(t, map[string]string{"SKILL.md": secSkillMD, "assets/" + n: bin}), "claude")
			if _, ok := skillFiles(s)["assets/"+n]; ok {
				t.Errorf("%s with a token in its bytes was imported", n)
			}
			if !hasWarning(s, "assets/"+n+" skipped: secret-shaped content") {
				t.Errorf("no warning for %s: %v", n, s.Warnings)
			}
		})
	}
}

// A PEM block inside a real PNG is refused.
func TestBinaryMagicPEMRefused(t *testing.T) {
	png := "\x89PNG\r\n\x1a\n\x00\x00" + pemBody + "\x00"
	files := map[string]string{"SKILL.md": secSkillMD, "assets/logo.png": png}
	s := one(t, tierImporter(t, files), "claude")
	if _, ok := skillFiles(s)["assets/logo.png"]; ok {
		t.Errorf("PNG with a PEM block was imported")
	}
}

// RIFF alone is not a WEBP magic: a RIFF/WAVE file under .webp gets the text
// scan, which refuses the PEM block.
func TestBinaryMagicRIFFNeedsWEBP(t *testing.T) {
	wav := "RIFF\x00\x00\x00\x00WAVEfmt " + "\x00\x01\x00\x00" + pemBody
	s := one(t, tierImporter(t, map[string]string{"SKILL.md": secSkillMD, "assets/sound.webp": wav}), "claude")
	if _, ok := skillFiles(s)["assets/sound.webp"]; ok {
		t.Errorf("RIFF/WAVE file with a PEM block under .webp was imported")
	}
	if !hasWarning(s, "assets/sound.webp skipped: secret-shaped content") {
		t.Errorf("no secret warning for the RIFF/WAVE file: %v", s.Warnings)
	}
}
