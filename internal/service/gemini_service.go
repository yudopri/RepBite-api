package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"gymrat/internal/model"
)

// Error sentinel hasil analisis. Handler memetakannya ke status HTTP:
// ErrUnsupportedMediaType -> 415, ErrInvalidGeminiResponse -> 502.
var (
	ErrUnsupportedMediaType  = errors.New("format gambar tidak didukung (gunakan JPEG/PNG/WebP/GIF)")
	ErrInvalidGeminiResponse = errors.New("respons Gemini tidak sesuai format yang diharapkan")
)

const defaultGeminiBaseURL = "https://generativelanguage.googleapis.com/v1beta"

// systemPrompt memaksa model membalas JSON murni sesuai kontrak
// model.GeminiAnalysis. Field dan satuannya ditulis eksplisit per item
// agar mobile tidak perlu menebak-nebak nama field.
const geminiSystemPrompt = `Kamu adalah asisten analisis nutrisi. Tugasmu menganalisis foto makanan yang diberikan pengguna.

Aturan balasan (wajib):
- Balas HANYA JSON valid. Tanpa teks lain, tanpa penjelasan, tanpa markdown code fence.
- Bentuk JSON persis seperti ini:
{"items":[{"nama_makanan":"nasi putih","estimasi_gram":150,"kalori_kkal":195,"protein_g":4.3,"karbohidrat_g":42.8,"lemak_g":0.5}],"total":{"estimasi_gram":150,"kalori_kkal":195,"protein_g":4.3,"karbohidrat_g":42.8,"lemak_g":0.5}}
- "items" berisi satu entri untuk SETIAP makanan/minuman berbeda yang terlihat di foto.
- Semua angka adalah angka JSON biasa (bukan string): estimasi_gram dalam gram, kalori_kkal dalam kkal, protein_g/karbohidrat_g/lemak_g dalam gram.
- Estimasi harus masuk akal berdasarkan porsi yang terlihat; bila ragu, pilih nilai wajar untuk porsi rata-rata.
- "total" adalah jumlah seluruh items.
- Bila foto bukan makanan, kembalikan {"items":[],"total":{"estimasi_gram":0,"kalori_kkal":0,"protein_g":0,"karbohidrat_g":0,"lemak_g":0}}.

Gunakan bahasa Indonesia untuk nama_makanan.`

// GeminiService memanggil Gemini Developer API (free tier) lewat REST
// net/http biasa; tidak ada SDK tambahan.
type GeminiService struct {
	apiKey  string
	model   string
	baseURL string
	client  *http.Client
}

func NewGeminiService(apiKey, modelName string, timeout time.Duration) *GeminiService {
	return &GeminiService{
		apiKey:  apiKey,
		model:   modelName,
		baseURL: defaultGeminiBaseURL,
		client:  &http.Client{Timeout: timeout},
	}
}

// --- Bentuk request/response REST Gemini -----------------------------------

type geminiInlineData struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type geminiPart struct {
	Text       string            `json:"text,omitempty"`
	InlineData *geminiInlineData `json:"inlineData,omitempty"`
}

type geminiContent struct {
	Parts []geminiPart `json:"parts"`
}

// generationConfig untuk Gemini 3.x: parameter sampling lama
// (temperature/top_p/top_k) tidak lagi dipakai — jangan kirim.
type geminiGenerationConfig struct {
	MaxOutputTokens  int    `json:"maxOutputTokens,omitempty"`
	ResponseMimeType string `json:"responseMimeType,omitempty"`
}

type geminiRequest struct {
	SystemInstruction *geminiContent         `json:"systemInstruction,omitempty"`
	Contents          []geminiContent        `json:"contents"`
	GenerationConfig  geminiGenerationConfig `json:"generationConfig"`
}

type geminiResponse struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
}

// Analyze mengirim satu gambar ke Gemini dan mengembalikan analisis
// terstruktur. MIME type dideteksi dari isi file (sniffing), bukan dari
// header upload, agar file yang menyamar tidak lolos.
func (s *GeminiService) Analyze(ctx context.Context, image []byte) (*model.GeminiAnalysis, error) {
	if len(image) == 0 {
		return nil, ErrUnsupportedMediaType
	}
	mimeType := http.DetectContentType(image)
	switch mimeType {
	case "image/jpeg", "image/png", "image/webp", "image/gif":
		// didukung
	default:
		return nil, fmt.Errorf("%w: terdeteksi %s", ErrUnsupportedMediaType, mimeType)
	}

	payload := geminiRequest{
		SystemInstruction: &geminiContent{Parts: []geminiPart{{Text: geminiSystemPrompt}}},
		Contents: []geminiContent{{Parts: []geminiPart{
			{Text: "Analisis foto makanan ini dan kembalikan JSON sesuai instruksi sistem."},
			{InlineData: &geminiInlineData{
				MimeType: mimeType,
				Data:     base64.StdEncoding.EncodeToString(image),
			}},
		}}},
		GenerationConfig: geminiGenerationConfig{
			MaxOutputTokens:  2048,
			ResponseMimeType: "application/json",
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode request Gemini: %w", err)
	}

	url := fmt.Sprintf("%s/models/%s:generateContent", strings.TrimRight(s.baseURL, "/"), s.model)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("buat request Gemini: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	// Header resmi Gemini; sengaja tidak lewat query string (?key=)
	// agar API key tidak muncul di URL/log.
	req.Header.Set("x-goog-api-key", s.apiKey)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("panggil Gemini API: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("baca respons Gemini: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Gemini API status %d: %s", resp.StatusCode, truncateForError(string(respBody), 256))
	}

	var gr geminiResponse
	if err := json.Unmarshal(respBody, &gr); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidGeminiResponse, err)
	}
	var texts []string
	for _, cand := range gr.Candidates {
		for _, part := range cand.Content.Parts {
			if strings.TrimSpace(part.Text) != "" {
				texts = append(texts, part.Text)
			}
		}
	}
	if len(texts) == 0 {
		return nil, fmt.Errorf("%w: tidak ada teks pada candidates", ErrInvalidGeminiResponse)
	}
	return parseGeminiAnalysis(strings.Join(texts, "\n"))
}

// parseGeminiAnalysis mengurai teks balasan model menjadi GeminiAnalysis.
// Model yang diminta JSON murni kadang tetap membungkusnya dalam code
// fence markdown; fence itu dibuang secara defensif sebelum unmarshal.
func parseGeminiAnalysis(text string) (*model.GeminiAnalysis, error) {
	cleaned := stripCodeFence(strings.TrimSpace(text))
	var analysis model.GeminiAnalysis
	if err := json.Unmarshal([]byte(cleaned), &analysis); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidGeminiResponse, err)
	}
	if err := normalizeAndValidate(&analysis); err != nil {
		return nil, err
	}
	return &analysis, nil
}

func stripCodeFence(s string) string {
	if !strings.HasPrefix(s, "```") {
		return s
	}
	s = strings.TrimPrefix(s, "```")
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = s[idx+1:]
	}
	s = strings.TrimSuffix(strings.TrimSpace(s), "```")
	return strings.TrimSpace(s)
}

// normalizeAndValidate membersihkan nama item, menolak angka negatif /
// NaN / Inf, dan menghitung total sendiri bila model tidak mengisinya.
func normalizeAndValidate(a *model.GeminiAnalysis) error {
	if len(a.Items) == 0 {
		return fmt.Errorf("%w: items kosong", ErrInvalidGeminiResponse)
	}
	var computed model.GeminiTotal
	for i := range a.Items {
		item := &a.Items[i]
		item.NamaMakanan = strings.TrimSpace(item.NamaMakanan)
		if item.NamaMakanan == "" {
			return fmt.Errorf("%w: ada item tanpa nama_makanan", ErrInvalidGeminiResponse)
		}
		for _, n := range []float64{item.EstimasiGram, item.KaloriKkal, item.ProteinG, item.KarbohidratG, item.LemakG} {
			if math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
				return fmt.Errorf("%w: angka nutrisi tidak valid pada %q", ErrInvalidGeminiResponse, item.NamaMakanan)
			}
		}
		computed.EstimasiGram += item.EstimasiGram
		computed.KaloriKkal += item.KaloriKkal
		computed.ProteinG += item.ProteinG
		computed.KarbohidratG += item.KarbohidratG
		computed.LemakG += item.LemakG
	}
	if a.Total == (model.GeminiTotal{}) {
		a.Total = computed
	} else {
		for _, n := range []float64{a.Total.EstimasiGram, a.Total.KaloriKkal, a.Total.ProteinG, a.Total.KarbohidratG, a.Total.LemakG} {
			if math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
				return fmt.Errorf("%w: angka total tidak valid", ErrInvalidGeminiResponse)
			}
		}
	}
	return nil
}

func truncateForError(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "..."
}
