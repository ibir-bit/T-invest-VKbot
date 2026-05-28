package routes

import (
	"bot/internal/service"
	"fmt"
	"log"
	"strings"

	pb "opensource.tbank.ru/invest/invest-go/proto"
)

func GetPortfolio(token, id string) (string, error) {
	client, err := service.CreateInvestClient(token)
	if err != nil {
		return "", err
	}
	defer func() {
		// Используем уникальное имя переменной, чтобы избежать shadowing
		if stopErr := client.Stop(); stopErr != nil {
			log.Printf("ошибка при остановке клиента в роутах портфеля: %v", stopErr)
		}
	}()

	newservice := client.NewOperationsServiceClient()
	newinstr := client.NewInstrumentsServiceClient()
	marketData := client.NewMarketDataServiceClient()

	portfolio, err := newservice.GetPortfolio(id, pb.PortfolioRequest_RUB)
	if err != nil {
		return "", err
	}

	positions := portfolio.GetPositions()
	var builder strings.Builder

	for _, pos := range positions {
		figi := pos.GetFigi()
		name := figi

		resp, err := newinstr.InstrumentByFigi(figi)
		if err == nil {
			name = resp.GetInstrument().GetName()
		}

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
		totalCost := averagePrice * quantity // Общая стоимость позиции при покупке

		if totalCost > 0 {
			yieldPercent = (yield / totalCost) * 100
		}

		var sign string
		if yield > 0 {
			sign = "+"
		}

		fmt.Fprintf(&builder, "🏢 %s\n💰 Текущая: %.2f | Средняя: %.2f | Кол-во: %.2f шт. \n📈 Доходность: %s%.2f руб. (%s%.2f%%)\n\n",
			name, currentPrice, averagePrice, quantity, sign, yield, sign, yieldPercent)
	}

	return builder.String(), nil
}
