package main

import (
	"bot/internal/database"
	"bot/internal/vkbot"
	"log"

	"github.com/joho/godotenv"
)

func main() {
	// 1. Сначала грузим переменные окружения
	if err := godotenv.Load(); err != nil {
		log.Fatal("Ошибка загрузки .env файла")
	}

	// 2. Инициализируем БД
	db, err := database.InitDB()
	if err != nil {
		log.Fatalf("Ошибка подключения к БД: %v", err)
	}

	// 3. Запускаем бота
	vkbot.StartVKBot(db)
}
