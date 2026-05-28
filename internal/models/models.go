package models

import (
	"time"
)

type User struct {
	ID        uint   `gorm:"primary_key"`
	VKID      int    `gorm:"not null;unique"`
	Token     string // Изменили на string и убрали not null
	CreatedAt time.Time
	State     string
	AccountID string
}
