package routes

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"opensource.tbank.ru/invest/invest-go/investgo"
	pb "opensource.tbank.ru/invest/invest-go/proto"
)

// --- 1. МОК ДЛЯ REDIS ---
type MockCache struct {
	storage map[string]string
}

func (m *MockCache) Get(ctx context.Context, key string) (string, error) {
	val, ok := m.storage[key]
	if !ok {
		return "", fmt.Errorf("not found")
	}
	return val, nil
}

func (m *MockCache) Set(ctx context.Context, key string, value interface{}, expiration time.Duration) error {
	m.storage[key] = value.(string)
	return nil
}

// --- 2. МОКИ ДЛЯ Т-БАНКА (ТЕПЕРЬ ВСЕ С ОБЕРТКАМИ investgo) ---
type MockOperations struct{}

func (m *MockOperations) GetPortfolio(id string, cur pb.PortfolioRequest_CurrencyRequest) (*investgo.PortfolioResponse, error) {
	return &investgo.PortfolioResponse{
		PortfolioResponse: &pb.PortfolioResponse{
			Positions: []*pb.PortfolioPosition{
				{Figi: "AAPL_FIGI"},
			},
		},
	}, nil
}

type MockInstruments struct{}

func (m *MockInstruments) InstrumentByFigi(figi string) (*investgo.InstrumentResponse, error) {
	return &investgo.InstrumentResponse{
		InstrumentResponse: &pb.InstrumentResponse{
			Instrument: &pb.Instrument{Name: "Apple Inc."},
		},
	}, nil
}

type MockMarketData struct{}

func (m *MockMarketData) GetLastPrices(figis []string) (*investgo.GetLastPricesResponse, error) {
	return &investgo.GetLastPricesResponse{
		GetLastPricesResponse: &pb.GetLastPricesResponse{
			LastPrices: []*pb.LastPrice{
				{Price: &pb.Quotation{Units: 175, Nano: 0}},
			},
		},
	}, nil
}

// --- 3. САМ ТЕСТ ---
func TestGetPortfolioAIAnalysis_Success(t *testing.T) {
	// Создаем заглушку ответа от GigaChat
	gigaChatMockResponse := `{
        "choices": [
            {
                "message": {
                    "content": "{\"verdict\": \"BUY\", \"arguments\": [\"Компания растет\", \"Хороший отчет\"]}"
                }
            }
        ]
    }`

	// Стартуем фейковый локальный веб-сервер
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(gigaChatMockResponse))
	}))
	defer server.Close()

	// Собираем сервис, подсовывая ему обновленные моки
	service := &AnalysisService{
		GigaChatBaseURL:    server.URL,
		HTTPClient:         server.Client(),
		Cache:              &MockCache{storage: make(map[string]string)},
		OperationsService:  &MockOperations{},
		InstrumentsService: &MockInstruments{},
		MarketDataService:  &MockMarketData{},
	}

	// Создаем менеджер токенов с уже "живым" токеном
	tm := &TokenManager{
		Token:     "mock-ai-token",
		ExpiresAt: time.Now().Add(1 * time.Hour),
	}

	// Запускаем тестирование функции
	result, err := service.GetPortfolioAIAnalysis("fake_account_123", tm)

	// Проверяем результаты
	if err != nil {
		t.Fatalf("Функция вернула ошибку: %v", err)
	}

	if !strings.Contains(result, "🟢 ПОКУПАТЬ (BUY)") {
		t.Errorf("Ожидался вердикт ПОКУПАТЬ, но метод вернул: %s", result)
	}

	if !strings.Contains(result, "Apple Inc.") {
		t.Errorf("Ожидалось имя акции Apple Inc., но метод вернул: %s", result)
	}
}
