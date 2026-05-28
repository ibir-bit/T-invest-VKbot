package service

import (
	"context"

	"go.uber.org/zap"
	"opensource.tbank.ru/invest/invest-go/investgo"
)

// createInvestClient создает уникального клиента для конкретного пользователя
func CreateInvestClient(userToken string) (*investgo.Client, error) {
	// 1. Заполняем конфигурацию программно твоими параметрами
	config := investgo.Config{
		EndPoint:                      "invest-public-api.tinkoff.ru:443",
		Token:                         userToken, // <-- Подставляем токен из базы данных!
		AppName:                       "api_bot", // Или название твоего бота
		AccountId:                     "",        // Оставляем пустым (счета можно получать методами API)
		DisableResourceExhaustedRetry: false,
		DisableAllRetry:               false,
		MaxRetries:                    3,
	}

	ctx := context.Background()

	// 2. Создаем логгер.
	// Метод investgo.NewClient строго требует 3 аргумента: ctx, config и logger.
	zapLogger, err := zap.NewProduction()
	if err != nil {
		return nil, err
	}
	logger := zapLogger.Sugar() // SDK отлично принимает SugaredLogger из zap

	// 3. Создаем и возвращаем клиента
	client, err := investgo.NewClient(ctx, config, logger)
	return client, err
}
