package service

import "testing"

const validGeminiJSON = `{
  "items": [
    {"nama_makanan":"nasi putih","estimasi_gram":150,"kalori_kkal":195,"protein_g":4.3,"karbohidrat_g":42.8,"lemak_g":0.5},
    {"nama_makanan":"ayam goreng","estimasi_gram":100,"kalori_kkal":250,"protein_g":26,"karbohidrat_g":3,"lemak_g":14}
  ],
  "total": {"estimasi_gram":250,"kalori_kkal":445,"protein_g":30.3,"karbohidrat_g":45.8,"lemak_g":14.5}
}`

func TestParseGeminiAnalysisValidJSON(t *testing.T) {
	got, err := parseGeminiAnalysis(validGeminiJSON)
	if err != nil {
		t.Fatalf("parseGeminiAnalysis: %v", err)
	}
	if len(got.Items) != 2 {
		t.Fatalf("items = %d, mau 2", len(got.Items))
	}
	if got.Items[0].NamaMakanan != "nasi putih" || got.Total.KaloriKkal != 445 {
		t.Fatalf("hasil tidak sesuai: %+v total=%+v", got.Items[0], got.Total)
	}
}

func TestParseGeminiAnalysisStripsCodeFence(t *testing.T) {
	fenced := "```json\n" + validGeminiJSON + "\n```"
	got, err := parseGeminiAnalysis(fenced)
	if err != nil {
		t.Fatalf("parseGeminiAnalysis(fenced): %v", err)
	}
	if len(got.Items) != 2 {
		t.Fatalf("fenced: items = %d, mau 2", len(got.Items))
	}
}

func TestParseGeminiAnalysisComputesMissingTotal(t *testing.T) {
	noTotal := `{"items":[{"nama_makanan":"telur rebus","estimasi_gram":50,"kalori_kkal":78,"protein_g":6.3,"karbohidrat_g":0.6,"lemak_g":5.3}]}`
	got, err := parseGeminiAnalysis(noTotal)
	if err != nil {
		t.Fatalf("parseGeminiAnalysis: %v", err)
	}
	if got.Total.KaloriKkal != 78 || got.Total.ProteinG != 6.3 {
		t.Fatalf("total seharusnya dihitung dari items, dapat %+v", got.Total)
	}
}

func TestParseGeminiAnalysisRejectsInvalid(t *testing.T) {
	cases := map[string]string{
		" bukan json ":        `foto ini bukan makanan`,
		"items kosong":        `{"items":[],"total":{"estimasi_gram":0,"kalori_kkal":0,"protein_g":0,"karbohidrat_g":0,"lemak_g":0}}`,
		"angka negatif":       `{"items":[{"nama_makanan":"x","estimasi_gram":10,"kalori_kkal":-5,"protein_g":0,"karbohidrat_g":0,"lemak_g":0}]}`,
		"nama kosong":         `{"items":[{"nama_makanan":"  ","estimasi_gram":10,"kalori_kkal":5,"protein_g":0,"karbohidrat_g":0,"lemak_g":0}]}`,
		"angka berupa string": `{"items":[{"nama_makanan":"x","estimasi_gram":"10","kalori_kkal":5,"protein_g":0,"karbohidrat_g":0,"lemak_g":0}]}`,
	}
	for name, input := range cases {
		if _, err := parseGeminiAnalysis(input); err == nil {
			t.Errorf("%s: seharusnya ditolak, tapi berhasil diparse", name)
		}
	}
}
