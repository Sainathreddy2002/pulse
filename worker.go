package main

import (
	"context"
	"encoding/json"
	"log"
	"pulse/email"
	"pulse/repository"
	"time"

	"github.com/redis/go-redis/v9"
)

const maxAttempts = 5

func Run(repo *repository.OutboxRepository, userRepo *repository.UserRepository, mailer *email.Sender, rdb *redis.Client) {
	ctx := context.Background()
	for {
		processes, err := repo.GetProcesses(10)
		if err != nil {
			log.Println(err)
			time.Sleep(time.Second)
			continue
		}
		if len(processes) == 0 {
			time.Sleep(50 * time.Millisecond)
			continue
		}

		for _, p := range processes {
			follower, followerErr := userRepo.Me(p.CausedBy)
			if followerErr != nil {
				log.Println(followerErr)
				if err := repo.RecordFailure(p.ID, maxAttempts); err != nil {
					log.Println(err)
				}
				continue
			}

			recipient, recipientErr := userRepo.Me(p.ReceivedBy)
			if recipientErr != nil {
				log.Println(recipientErr)
				if err := repo.RecordFailure(p.ID, maxAttempts); err != nil {
					log.Println(err)
				}
				continue
			}

			msg := follower.UserName + " started following you"
			payload, _ := json.Marshal(map[string]any{
				"userId": p.ReceivedBy,
				"body":   msg,
			})
			if p.Type == "redis" {
				if err := rdb.Publish(ctx, "pulse:notify", payload).Err(); err != nil {
					if err := repo.RecordFailure(p.ID, maxAttempts); err != nil {
						log.Println(err)
					}
					continue
				}
			} else if p.Type == "email" {

				subject := "New follower on Pulse"
				body := msg + "\n\n— Pulse"
				if err := mailer.Send(recipient.Email, subject, body); err != nil {
					log.Println("email send failed:", err)
					if err := repo.RecordFailure(p.ID, maxAttempts); err != nil {
						log.Println(err)
					}
					continue
				}
			} else {
				continue
			}

			if err := repo.MarkProcessed(p.ID); err != nil {
				log.Println(err)
			}
		}
	}
}
