package vkbot

import (
	"bot/internal/models"
	"bot/internal/routes"
	"bot/internal/security"
	"bot/internal/service"
	"context"
	"crypto/tls"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/SevereCloud/vksdk/v2/api"
	"github.com/SevereCloud/vksdk/v2/events"
	"github.com/SevereCloud/vksdk/v2/longpoll-bot"
	"github.com/SevereCloud/vksdk/v2/object"
	"github.com/joho/godotenv"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	investapi "opensource.tbank.ru/invest/invest-go/proto"
)

func StartVKBot(db *gorm.DB) {
	if err := godotenv.Load(); err != nil {
		log.Println("⚠️ Предупреждение: файл .env не найден, используются переменные системы")
	}

	encryptionKey := os.Getenv("ENCRYPTION_KEY")
	if len(encryptionKey) != 32 {
		log.Fatal("❌ КРИТИЧЕСКАЯ ОШИБКА: ENCRYPTION_KEY в .env должен быть ровно 32 символа!")
	}

	vk := api.NewVK(os.Getenv("VK_TOKEN"))
	gigaTokenManager := &routes.TokenManager{}

	rdb := redis.NewClient(&redis.Options{
		Addr:     getEnv("REDIS_ADDR", "localhost:6379"),
		Password: "",
		DB:       0,
	})

	group, err := vk.GroupsGetByID(nil)
	if err != nil {
		log.Fatalf("Ошибка получения группы: %v", err)
	}

	lp, err := longpoll.NewLongPoll(vk, group[0].ID)
	if err != nil {
		log.Fatalf("Ошибка запуска Long Poll: %v", err)
	}

	lp.MessageNew(func(_ context.Context, obj events.MessageNewObject) {
		var user models.User
		db.FirstOrCreate(&user, models.User{VKID: obj.Message.FromID})
		msg := obj.Message.Text

		decryptedToken, _ := security.Decrypt(user.Token, encryptionKey)

		switch msg {
		case "Начать", "начать", "/start":
			user.State = "main"
			db.Save(&user)
			sendMessage(vk, obj.Message.PeerID, "👋 Привет! Я бот для управления портфелем.\nВыбери действие:", buildMainMenu())

		case "Главное меню":
			user.State = "main"
			db.Save(&user)
			sendMessage(vk, obj.Message.PeerID, "🏠 Главное меню:", buildMainMenu())
		case "О Боте":
			user.State = "about"
			db.Save(&user)
			sendMessage(vk, obj.Message.PeerID, "Данный бот создан для удобства отслеживания состояния вашего брокерского счёта в VK.\nСервис предоставляется «как есть» (AS IS). Информация и аналитика формируются автоматически с использованием искусственного интеллекта и могут содержать ошибки, неточности или устаревшие данные.\nПредоставленная информация не является индивидуальной инвестиционной рекомендацией (ИИР), инвестиционным консультированием или призывом к совершению сделок с финансовыми инструментами.\nПользователь самостоятельно принимает все инвестиционные решения и несёт полную ответственность за возможные финансовые результаты.", buildMainMenu())

		case "Токен Тинькофф Инвестиции":
			user.State = "token"
			db.Save(&user)
			sendMessage(vk, obj.Message.PeerID, "🔑 Токен — это ключ к портфелю. Получить можно в приложении Т-Инвестиции.\nТебе нужен раздел \"Токены T‑Bank Invest API\" → \"Создать токен\".\nВыбираешь один конкретный счёт и оставляешь пункт \"Только просмотр\".\nДалее просто отправь его мне в чат!", nil)

		case "Мой портфель":
			if decryptedToken == "" {
				sendMessage(vk, obj.Message.PeerID, "❌ Токен не установлен!", buildMainMenu())
				return
			}
			data, err := routes.GetPortfolio(decryptedToken, user.AccountID)
			if err != nil {
				sendMessage(vk, obj.Message.PeerID, "Ошибка получения данных.", buildMainMenu())
			} else {
				sendLongMessage(vk, obj.Message.PeerID, data, buildMainMenu())
			}

		// ИЗМЕНЕННЫЙ БЛОК AI АНАЛИТИКИ
		case "AI Аналитика":
			if decryptedToken == "" {
				sendMessage(vk, obj.Message.PeerID, "❌ Сначала установите токен.", buildMainMenu())
				return
			}
			sendMessage(vk, obj.Message.PeerID, "⏳ Анализирую... Это может занять пару секунд. Данные обновляется ежедневно.", nil)

			// Создаем gRPC клиент под конкретного юзера
			investClient, err := service.CreateInvestClient(decryptedToken)
			if err != nil {
				sendMessage(vk, obj.Message.PeerID, "❌ Ошибка авторизации в Т-Банке.", buildMainMenu())
				return
			}
			defer func() {
				// Переименовали err в stopErr, чтобы не злить линтер
				if stopErr := investClient.Stop(); stopErr != nil {
					log.Printf("ошибка при остановке инвестиционного клиента: %v", stopErr)
				}
			}()

			// Настраиваем обход Минцифры сертификатов для GigaChat
			tr := &http.Transport{
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
			}
			httpClient := &http.Client{Timeout: 20 * time.Second, Transport: tr}

			// Инициализируем наш сервис аналитики
			analyzer := &routes.AnalysisService{
				GigaChatBaseURL:    "https://gigachat.devices.sberbank.ru",
				HTTPClient:         httpClient,
				Cache:              &routes.RedisAdapter{Client: rdb}, // Подставляем наш адаптер
				OperationsService:  investClient.NewOperationsServiceClient(),
				InstrumentsService: investClient.NewInstrumentsServiceClient(),
				MarketDataService:  investClient.NewMarketDataServiceClient(),
			}

			inv, err := analyzer.GetPortfolioAIAnalysis(user.AccountID, gigaTokenManager)
			if err != nil {
				sendMessage(vk, obj.Message.PeerID, "❌ Ошибка ИИ.", buildMainMenu())
			} else {
				sendLongMessage(vk, obj.Message.PeerID, inv, buildMainMenu())
			}

		default:
			if user.State == "token" {
				client, err := service.CreateInvestClient(msg)
				if err != nil {
					sendMessage(vk, obj.Message.PeerID, "❌ Неверный токен.", buildMainMenu())
					return
				}
				defer func() {
					if err = client.Stop(); err != nil {
						log.Printf("ошибка при остановке клиента: %v", err)
					}
				}()

				status := investapi.AccountStatus_ACCOUNT_STATUS_OPEN
				acc, err := client.NewUsersServiceClient().GetAccounts(&status)
				if err != nil || len(acc.GetAccounts()) == 0 {
					sendMessage(vk, obj.Message.PeerID, "❌ Счета не найдены.", buildMainMenu())
					return
				}

				encToken, _ := security.Encrypt(msg, encryptionKey)
				user.Token = encToken
				user.AccountID = acc.GetAccounts()[0].GetId()
				user.State = "main"
				db.Save(&user)
				sendMessage(vk, obj.Message.PeerID, "✅ Токен сохранен!", buildMainMenu())
			} else {
				sendMessage(vk, obj.Message.PeerID, "❓ Неизвестная команда.", buildMainMenu())
			}
		}
	})

	if err := lp.Run(); err != nil {
		log.Fatalf("критическая ошибка LongPoll (VK bot остановлен): %v", err)
	}
}

func sendMessage(vk *api.VK, peerID int, text string, kb *object.MessagesKeyboard) {
	params := api.Params{"peer_id": peerID, "message": text, "random_id": time.Now().UnixNano()}
	if kb != nil {
		params["keyboard"] = kb.ToJSON()
	}

	// Оставили только один вызов с правильной проверкой ошибки
	if _, err := vk.MessagesSend(params); err != nil {
		log.Printf("ошибка отправки сообщения в ВК: %v", err)
	}
}

func sendLongMessage(vk *api.VK, peerID int, text string, kb *object.MessagesKeyboard) {
	runes := []rune(text)
	if len(runes) <= 4000 {
		sendMessage(vk, peerID, text, kb)
		return
	}
	sendMessage(vk, peerID, string(runes[:4000]), nil)
}

func buildMainMenu() *object.MessagesKeyboard {
	k := object.NewMessagesKeyboard(false)
	k.AddRow()
	k.AddTextButton("Мой портфель", "", "positive")
	k.AddRow()
	k.AddTextButton("Токен Тинькофф Инвестиции", "", "primary")
	k.AddTextButton("AI Аналитика", "", "primary")
	k.AddRow()
	k.AddTextButton("О Боте", "", "primary")
	return k
}

func getEnv(key, fallback string) string {
	if value, exists := os.LookupEnv(key); exists {
		return value
	}
	return fallback
}
