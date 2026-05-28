package routes

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"opensource.tbank.ru/invest/invest-go/investgo"
	pb "opensource.tbank.ru/invest/invest-go/proto"
)

// Интерфейс для подмены Redis в тестах
type Cache interface {
	Get(ctx context.Context, key string) (string, error)
	Set(ctx context.Context, key string, value interface{}, expiration time.Duration) error
}

// Структура-контейнер для внешних зависимостей
type AnalysisService struct {
	GigaChatBaseURL    string
	HTTPClient         *http.Client
	Cache              Cache
	OperationsService  YourOperationsServiceClient
	InstrumentsService YourInstrumentsServiceClient
	MarketDataService  YourMarketDataServiceClient
}

type YourOperationsServiceClient interface {
	GetPortfolio(accountID string, currency pb.PortfolioRequest_CurrencyRequest) (*investgo.PortfolioResponse, error)
}
type YourInstrumentsServiceClient interface {
	InstrumentByFigi(figi string) (*investgo.InstrumentResponse, error)
}
type YourMarketDataServiceClient interface {
	GetLastPrices(figi []string) (*investgo.GetLastPricesResponse, error)
}

type TokenManager struct {
	Token     string `json:"access_token"`
	ExpiresAt time.Time
}

type ChatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

type ChatRequest struct {
	Model             string    `json:"model"`
	Messages          []Message `json:"messages"`
	Stream            bool      `json:"stream"`
	RepetitionPenalty float64   `json:"repetition_penalty"`
}

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type AIRecommendation struct {
	Verdict   string   `json:"verdict"`
	Arguments []string `json:"arguments"`
}

func (s *AnalysisService) GetPortfolioAIAnalysis(accountId string, tm *TokenManager) (string, error) {
	var buffer string
	ctx := context.Background()

	AItoken, err := tm.GetToken(s.HTTPClient)
	if err != nil {
		return "", err
	}

	portfolio, err := s.OperationsService.GetPortfolio(accountId, pb.PortfolioRequest_RUB)
	if err != nil {
		return "", err
	}

	positions := portfolio.GetPositions()

	for _, pos := range positions {
		figi := pos.GetFigi()
		name := figi

		resp, err := s.InstrumentsService.InstrumentByFigi(figi)
		if err == nil {
			name = resp.GetInstrument().GetName()
		}

		cacheKey := fmt.Sprintf("ai_cache:%s:%s", accountId, figi)

		cachedVal, err := s.Cache.Get(ctx, cacheKey)
		if err == nil {
			buffer += cachedVal
			continue
		}

		var currentPrice float64
		prices, err := s.MarketDataService.GetLastPrices([]string{figi})
		if err == nil && len(prices.GetLastPrices()) > 0 {
			currentPrice = prices.GetLastPrices()[0].GetPrice().ToFloat()
		}

		var averagePrice float64
		if pos.AveragePositionPrice != nil {
			averagePrice = pos.AveragePositionPrice.ToFloat()
		}

		quantity := pos.GetQuantity().ToFloat()
		yield := pos.GetExpectedYield().ToFloat()

		var yieldPercent float64
		totalCost := averagePrice * quantity

		if totalCost > 0 {
			yieldPercent = (yield / totalCost) * 100
		}

		var sign string
		if yield > 0 {
			sign = "+"
		}

		// ТЕПЕРЬ ТУТ ВСЕ СИГНАТУРЫ НА МЕСТЕ
		prompt := fmt.Sprintf(`Ты жёсткий фондовый трейдер. Проанализируй позицию в портфеле: %s. 
Текущая цена актива: %.2f. Средняя цена покупки: %.2f. 
Текущая доходность позиции: %s%.2f%%. 
Дай свою краткую аналитику. Ответ верни СТРОГО в формате JSON следующей структуры:
{"verdict": "BUY или SELL или HOLD", "arguments": ["первый аргумент", "второй аргумент"]}`,
			name, currentPrice, averagePrice, sign, yieldPercent)

		req := ChatRequest{
			Model:             "gigachat-2-pro",
			Messages:          []Message{{Role: "user", Content: prompt}},
			Stream:            false,
			RepetitionPenalty: 1.0,
		}

		bodyBytes, err := json.Marshal(req)
		if err != nil {
			return "", err
		}

		body := bytes.NewBuffer(bodyBytes)

		apiURL := s.GigaChatBaseURL + "/api/v1/chat/completions"
		paper, err := http.NewRequest(http.MethodPost, apiURL, body)
		if err != nil {
			return "", err
		}

		paper.Header.Set("Content-Type", "application/json")
		paper.Header.Set("Accept", "application/json")
		paper.Header.Set("Authorization", "Bearer "+AItoken)

		gigaResp, err := s.HTTPClient.Do(paper)
		if err != nil {
			return "", err
		}

		responseBody, err := io.ReadAll(gigaResp.Body)
		_ = gigaResp.Body.Close()

		if err != nil {
			return "", err
		}

		var res ChatResponse
		if err := json.Unmarshal(responseBody, &res); err != nil {
			return "", fmt.Errorf("не удалось распарсить JSON ответа GigaChat: %w", err)
		}

		if len(res.Choices) > 0 {
			var rec AIRecommendation
			content := res.Choices[0].Message.Content

			start := strings.Index(content, "{")
			end := strings.LastIndex(content, "}")
			if start != -1 && end != -1 && end >= start {
				content = content[start : end+1]
			}

			err := json.Unmarshal([]byte(content), &rec)

			var stockText string
			stockText += fmt.Sprintf("📊 %s\n", name)

			if err != nil {
				stockText += fmt.Sprintf("Аналитика: %s\n\n", res.Choices[0].Message.Content)
			} else {
				var emoji string
				switch rec.Verdict {
				case "BUY":
					emoji = "🟢 ПОКУПАТЬ (BUY)"
				case "SELL":
					emoji = "🔴 ПРОДАВАТЬ (SELL)"
				default:
					emoji = "🟡 УДЕРЖИВАТЬ (HOLD)"
				}

				stockText += fmt.Sprintf("Позиция ИИ: %s\nАргументы:\n", emoji)
				for _, arg := range rec.Arguments {
					stockText += fmt.Sprintf("• %s\n", arg)
				}
				stockText += "\n"
			}

			buffer += stockText
			if err := s.Cache.Set(ctx, cacheKey, stockText, 24*time.Hour); err != nil {
				log.Printf("предупреждение: не удалось сохранить аналитику в кэш: %v", err)
			}
		}
	}
	return buffer, nil
}

func (tm *TokenManager) GetToken(client *http.Client) (string, error) {
	if tm.Token != "" && time.Now().Before(tm.ExpiresAt) {
		return tm.Token, nil
	}

	token := os.Getenv("GIGACHAT_AUTH_DATA")
	id := uuid.New().String()
	payload := strings.NewReader("scope=GIGACHAT_API_PERS")
	req, err := http.NewRequest(http.MethodPost, "https://ngw.devices.sberbank.ru:9443/api/v2/oauth", payload)
	if err != nil {
		return "", err
	}

	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("RqUID", id)
	req.Header.Set("Authorization", "Basic "+token)

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("не удалось прочитать ответ OAuth: %w", err)
	}

	if err := json.Unmarshal(body, &tm); err != nil {
		return "", fmt.Errorf("не удалось распарсить токен GigaChat: %w", err)
	}

	tm.ExpiresAt = time.Now().Add(29 * time.Minute)
	return tm.Token, nil
}

type RedisAdapter struct {
	Client *redis.Client
}

func (r *RedisAdapter) Get(ctx context.Context, key string) (string, error) {
	return r.Client.Get(ctx, key).Result()
}

func (r *RedisAdapter) Set(ctx context.Context, key string, value interface{}, expiration time.Duration) error {
	return r.Client.Set(ctx, key, value, expiration).Err()
}
