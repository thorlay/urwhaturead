package models

import (
	"time"

	"gorm.io/datatypes"
)

// NewsletterIssue belongs only to the private administrator inbox.
type NewsletterIssue struct {
	ID          uint64         `json:"id" gorm:"primaryKey"`
	IssueKey    string         `json:"-" gorm:"not null;uniqueIndex"`
	Subject     string         `json:"subject" gorm:"not null"`
	ReceivedAt  time.Time      `json:"received_at" gorm:"not null"`
	Payload     datatypes.JSON `json:"-"`
	Briefing    datatypes.JSON `json:"briefing,omitempty"`
	Status      string         `json:"status" gorm:"not null;index:newsletter_due"`
	Attempts    int            `json:"-" gorm:"not null"`
	NextAttempt time.Time      `json:"-" gorm:"not null;index:newsletter_due"`
}
