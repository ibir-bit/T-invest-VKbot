package routes

import (
	"bot/internal/service"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	pb "opensource.tbank.ru/invest/invest-go/proto"
)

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

func GetPortfolioAIAnalysis(Token, AccountId string, tm *TokenManager, rdb *redis.Client) (string, error) {
	var buffer string
	ctx := context.Background()

	AItoken, err := tm.GetToken()
	if err != nil {
		return "", err
	}

	client, err := service.CreateInvestClient(Token)
	if err != nil {
		return "", err
	}
	defer client.Stop()

	newservice := client.NewOperationsServiceClient()
	newinstr := client.NewInstrumentsServiceClient()
	marketData := client.NewMarketDataServiceClient()

	portfolio, err := newservice.GetPortfolio(AccountId, pb.PortfolioRequest_RUB)
	if err != nil {
		return "", err
	}

	positions := portfolio.GetPositions()

	tr := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}
	clients := &http.Client{Timeout: 20 * time.Second, Transport: tr}

	for _, pos := range positions {
		figi := pos.GetFigi()
		name := figi

		resp, err := newinstr.InstrumentByFigi(figi)
		if err == nil {
			name = resp.GetInstrument().GetName()
		}

		// 1. ПРОВЕРЯЕМ КЭШ REDIS
		cacheKey := fmt.Sprintf("ai_cache:%s:%s", AccountId, figi)

		cachedVal, err := rdb.Get(ctx, cacheKey).Result()
		if err == nil {
			// Данные найдены в кэше, добавляем в буфер
			buffer += cachedVal
			continue
		}

		// 2. ЕСЛИ КЭША НЕТ — СОБИРАЕМ ДАННЫЕ И СПРАШИВАЕМ ИИ
		var currentPrice float64
		prices, err := marketData.GetLastPrices([]string{figi})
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

		prompt := fmt.Sprintf(`Ты жёсткий фондовый трейдер. Дай объективную аналитику по этой бумаге. Учитывай геополитику, новости, выплаты, слухи и фундаментальные показатели. Не пиши никакого текста, кроме самого JSON-объекта.

Структура JSON:
{   
  "verdict": "Одно слово строго латиницей в верхнем регистре: BUY, SELL или HOLD",
  "arguments": [
    "Первый точечный аргумент, почему принято такое решение",
    "Второй точечный аргумент"
  ]
}   

Вводные:
Бумага: %s. Текущая цена рынка: %.2f руб. Средняя цена покупки: %.2f руб. Текущая бумажная доходность: %s%.2f%%`,
			name, currentPrice, averagePrice, sign, yieldPercent,
		)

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
		paper, err := http.NewRequest(http.MethodPost, "https://gigachat.devices.sberbank.ru/api/v1/chat/completions", body)
		if err != nil {
			return "", err
		}

		paper.Header.Set("Content-Type", "application/json")
		paper.Header.Set("Accept", "application/json")
		paper.Header.Set("Authorization", "Bearer "+AItoken)

		gigaResp, err := clients.Do(paper)
		if err != nil {
			return "", err
		}

		responseBody, err := io.ReadAll(gigaResp.Body)
		gigaResp.Body.Close()

		if err != nil {
			return "", err
		}

		var res ChatResponse
		json.Unmarshal(responseBody, &res)

		// 3. ОБРАБОТКА ОТВЕТА И СОХРАНЕНИЕ В КЭШ
		if len(res.Choices) > 0 {
			var rec AIRecommendation
			content := res.Choices[0].Message.Content

			// Умная очистка от мусора и форматирования Markdown (```json ... ```)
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

			// Добавляем текст акции в общий ответ
			buffer += stockText

			// Сохраняем в Redis на 24 часа
			rdb.Set(ctx, cacheKey, stockText, 24*time.Hour)
		}
	}
	return buffer, nil
}

func (tm *TokenManager) GetToken() (string, error) {
	// Берем токен из переменных окружения
	token := os.Getenv("GIGACHAT_AUTH_DATA")

	if tm.Token == "" || time.Now().After(tm.ExpiresAt) {
		tr := &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		}
		client := &http.Client{Timeout: 10 * time.Second, Transport: tr}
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
		defer resp.Body.Close()

		body, _ := io.ReadAll(resp.Body)
		json.Unmarshal(body, &tm)
		tm.ExpiresAt = time.Now().Add(29 * time.Minute)
		return tm.Token, nil
	}

	return tm.Token, nil
}
