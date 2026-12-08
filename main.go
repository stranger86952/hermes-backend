// File: main.go
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/go-sql-driver/mysql"
	"github.com/joho/godotenv"

	"github.com/stranger86952/hermes-backend/internal/ai"
	"github.com/stranger86952/hermes-backend/internal/handler"
	"github.com/stranger86952/hermes-backend/internal/middleware"
	"github.com/stranger86952/hermes-backend/internal/model"
	"github.com/stranger86952/hermes-backend/internal/repository"
	"github.com/stranger86952/hermes-backend/internal/service"
)

func main() {
	_ = godotenv.Load()

	db, err := initDB()
	if err != nil {
		log.Fatalf("DB Connection Error: %v", err)
	}
	defer db.Close()

	corsMW := middleware.NewCORSFromEnv()
	authMW, err := middleware.NewAuthMiddlewareFromEnv()
	if err != nil {
		log.Fatalf("Auth Middleware Setup Error: %v", err)
	}

	// 画像ストレージ（GCS_BUCKET_NAME があれば GCS、未設定なら ./uploads）
	var (
		imageStorage repository.ImageStorage
		localStorage *repository.LocalImageStorage
	)
	if bucket := strings.TrimSpace(os.Getenv("GCS_BUCKET_NAME")); bucket != "" {
		gcsStorage, gcsErr := repository.NewGCSImageStorage(
			context.Background(),
			bucket,
			strings.TrimSpace(os.Getenv("GCS_OBJECT_PREFIX")),
			strings.TrimSpace(os.Getenv("GCS_PUBLIC_BASE_URL")),
		)
		if gcsErr != nil {
			log.Fatalf("GCS Storage Setup Error: %v", gcsErr)
		}
		defer gcsStorage.Close()
		imageStorage = gcsStorage
		log.Printf("ImageStorage: Google Cloud Storage (bucket=%s)", bucket)
	} else {
		localStorage, err = repository.NewLocalImageStorage("./uploads", "/api/v1/uploads/files")
		if err != nil {
			log.Fatalf("Local Storage Setup Error: %v", err)
		}
		imageStorage = localStorage
		log.Println("ImageStorage: Local (./uploads)")
	}

	// Gemini クライアント ＆ Embedding プロバイダ
	geminiClient := ai.NewGeminiClientFromEnv("./uploads")
	embedder := ai.NewEmbedderFromEnv()

	// Repositories
	categoryRepo := repository.NewCategoryRepository(db)
	userRepo := repository.NewUserRepository(db)
	itemRepo := repository.NewItemRepository(db)
	orderRepo := repository.NewOrderRepository(db)
	notificationRepo := repository.NewNotificationRepository(db)
	engagementRepo := repository.NewEngagementRepository(db)
	negotiationRepo := repository.NewNegotiationRepository(db)
	aiRepo := repository.NewAIRepository(db)
	agentRepo := repository.NewAgentRepository(db)
	phase6Repo := repository.NewPhase6Repository(db)
	supportRepo := repository.NewSupportRepository(db)

	// Services
	notificationService := service.NewNotificationService(notificationRepo)
	categoryService := service.NewCategoryService(categoryRepo)
	authService := service.NewAuthService(userRepo)
	userService := service.NewUserService(userRepo)
	uploadService := service.NewUploadService(imageStorage)
	itemService := service.NewItemService(itemRepo, engagementRepo, embedder, notificationService)
	orderService := service.NewOrderService(orderRepo, notificationService)
	engagementService := service.NewEngagementService(engagementRepo, notificationService)
	negotiationService := service.NewNegotiationService(negotiationRepo, notificationService)
	agentService := service.NewAgentService(
		agentRepo,
		aiRepo,
		itemService,
		engagementService,
		negotiationService,
		orderService,
		notificationService,
		geminiClient,
	)
	aiService := service.NewAIService(aiRepo, geminiClient, itemService, engagementService, agentService)
	phase6Service := service.NewPhase6Service(phase6Repo)
	supportService := service.NewSupportService(supportRepo, notificationService)

	// Handlers
	categoryHandler := handler.NewCategoryHandler(categoryService)
	authHandler := handler.NewAuthHandler(authService, authMW)
	userHandler := handler.NewUserHandler(userService)
	uploadHandler := handler.NewUploadHandler(uploadService, localStorage)
	itemHandler := handler.NewItemHandler(itemService)
	orderHandler := handler.NewOrderHandler(orderService)
	socialHandler := handler.NewSocialHandler(engagementService, notificationService)
	negotiationHandler := handler.NewNegotiationHandler(negotiationService)
	aiHandler := handler.NewAIHandler(aiService)
	agentHandler := handler.NewAgentHandler(agentService)
	phase6Handler := handler.NewPhase6Handler(phase6Service)
	supportHandler := handler.NewSupportHandler(supportService)

	// Router
	r := chi.NewRouter()
	r.Use(chimw.RequestID)
	r.Use(chimw.RealIP)
	r.Use(chimw.Logger)
	r.Use(middleware.Recoverer)
	r.Use(corsMW)

	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		middleware.WriteError(w, http.StatusNotFound, model.ErrCodeNotFound, "指定されたエンドポイントが見つかりません。", nil)
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		middleware.WriteError(w, http.StatusMethodNotAllowed, model.ErrCodeMethodNotAllowed, "許可されていないHTTPメソッドです。", nil)
	})

	// ヘルスチェック
	healthHandler := func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if err := db.PingContext(ctx); err != nil {
			middleware.WriteError(w, http.StatusServiceUnavailable, model.ErrCodeInternalServerError, "データベースに接続できません。", nil)
			return
		}
		middleware.WriteJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	}
	r.Get("/health", healthHandler)
	r.Get("/api/v1/health", healthHandler)
	r.Get("/api/health", healthHandler)

	registerAPIRoutes := func(r chi.Router) {
		// 認証不要エンドポイント
		r.Get("/categories", categoryHandler.List)
		r.Post("/auth/signup", authHandler.Signup)
		r.Post("/auth/login", authHandler.Login)
		r.Get("/users/{userId}", userHandler.GetPublicUser)
		r.Get("/uploads/files/{filename}", uploadHandler.ServeLocalFile)
		r.Get("/items/{itemId}/comments", socialHandler.ListComments)

		// Phase 6: イベント（公開）
		r.Get("/events", phase6Handler.ListEvents)
		r.Get("/events/{eventId}", phase6Handler.GetEventDetail)

		// 任意認証エンドポイント
		r.With(authMW.OptionalAuth).Get("/items", itemHandler.List)
		r.With(authMW.OptionalAuth).Get("/items/{itemId}", itemHandler.GetDetail)
		r.With(authMW.OptionalAuth).Post("/internal/search/reindex", itemHandler.Reindex)

		// 内部スケジューラ用（X-Scheduler-Secret 検証）
		r.Post("/internal/agents/tick", agentHandler.Tick)

		// 認証必須エンドポイント
		r.Group(func(r chi.Router) {
			r.Use(authMW.RequireAuth)

			// Phase 0-1: 認証・プロフィール・画像アップロード
			r.Post("/auth/logout", authHandler.Logout)
			r.Get("/me", userHandler.GetMe)
			r.Patch("/me/profile", userHandler.UpdateMyProfile)
			r.Post("/uploads/images", uploadHandler.UploadImage)

			// Phase 6: ポイント・ウォレット履歴・招待コード・購入プレビュー
			r.Get("/me/points", phase6Handler.GetMyPoints)
			r.Get("/me/wallet-transactions", phase6Handler.ListMyWalletTransactions)
			r.Get("/me/referrals", phase6Handler.GetMyReferrals)
			r.Get("/me/invites", phase6Handler.GetMyReferrals)
			r.Post("/orders/preview", orderHandler.Preview)

			// Phase 2 & 7: 商品・出品者セール・取引・評価
			r.Post("/items", itemHandler.Create)
			r.Patch("/items/{itemId}", itemHandler.Update)
			r.Delete("/items/{itemId}", itemHandler.Delete)
			r.Put("/items/{itemId}/sale", itemHandler.SetSale)
			r.Delete("/items/{itemId}/sale", itemHandler.ClearSale)

			r.Post("/orders", orderHandler.Create)
			r.Get("/orders", orderHandler.List)
			r.Get("/orders/{orderId}", orderHandler.GetDetail)
			r.Patch("/orders/{orderId}/status", orderHandler.UpdateStatus)
			r.Post("/orders/{orderId}/reviews", orderHandler.CreateReview)

			// Phase 3: コメント・いいね・ウィッシュリスト・交渉・通知
			r.Post("/items/{itemId}/comments", socialHandler.CreateComment)
			r.Post("/items/{itemId}/like", socialHandler.LikeItem)
			r.Delete("/items/{itemId}/like", socialHandler.UnlikeItem)

			r.Get("/likes", socialHandler.ListLikes)
			r.Get("/wishlists", socialHandler.ListWishlists)
			r.Post("/wishlists", socialHandler.UpsertWishlist)
			r.Delete("/wishlists/{itemId}", socialHandler.DeleteWishlist)

			r.Post("/items/{itemId}/negotiations", negotiationHandler.StartOrGetThread)
			r.Get("/negotiations", negotiationHandler.ListThreads)
			r.Get("/negotiations/{threadId}/messages", negotiationHandler.ListMessages)
			r.Post("/negotiations/{threadId}/messages", negotiationHandler.CreateMessage)
			r.Post("/negotiations/{threadId}/offers/{messageId}/respond", negotiationHandler.RespondOffer)

			r.Get("/notifications", socialHandler.ListNotifications)
			r.Patch("/notifications/{notificationId}/read", socialHandler.MarkNotificationRead)

			// Phase 4: AI単一窓口・サイズ推定・AI設定
			r.Get("/ai/settings", aiHandler.GetSettings)
			r.Patch("/ai/settings", aiHandler.UpdateSettings)
			r.Get("/ai/sessions", aiHandler.ListSessions)
			r.Get("/ai/sessions/{sessionId}/messages", aiHandler.ListSessionMessages)
			r.Post("/ai/estimate-size", aiHandler.EstimateSize)
			r.Post("/ai/chat", aiHandler.Chat)

			// Phase 5: 自律エージェント
			r.Get("/agents/tasks", agentHandler.ListTasks)
			r.Post("/agents/tasks", agentHandler.CreateTask)
			r.Patch("/agents/tasks/{taskId}", agentHandler.UpdateTask)
			r.Delete("/agents/tasks/{taskId}", agentHandler.DeleteTask)
			r.Get("/agents/tasks/{taskId}/logs", agentHandler.ListLogs)
			r.Post("/agents/tasks/{taskId}/run", agentHandler.RunTask)

			// Phase 7: 運営への連絡（SSOT /support/tickets 正本 + /support/inquiries エイリアス）
			r.Post("/support/tickets", supportHandler.CreateTicket)
			r.Get("/support/tickets", supportHandler.ListTickets)
			r.Get("/support/tickets/{ticketId}", supportHandler.GetTicketDetail)
			r.Get("/support/tickets/{ticketId}/messages", supportHandler.ListMessages)
			r.Post("/support/tickets/{ticketId}/messages", supportHandler.CreateMessage)

			r.Post("/support/inquiries", supportHandler.CreateTicket)
			r.Get("/support/inquiries", supportHandler.ListTickets)
			r.Get("/support/inquiries/{ticketId}", supportHandler.GetTicketDetail)
			r.Get("/support/inquiries/{ticketId}/messages", supportHandler.ListMessages)
			r.Post("/support/inquiries/{ticketId}/messages", supportHandler.CreateMessage)
		})
	}

	r.Route("/api/v1", registerAPIRoutes)
	r.Route("/api", registerAPIRoutes)

	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = "8080"
	}

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      90 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		log.Printf("Hermes backend listening on :%s", port)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("HTTP server error: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("Graceful shutdown error: %v", err)
	}
}

func initDB() (*sql.DB, error) {
	dbUser := getEnvFirst("MYSQL_USER", "DB_USER")
	dbPwd := getEnvFirst("MYSQL_PWD", "DB_PASS")
	dbName := getEnvFirst("MYSQL_DATABASE", "DB_NAME")
	dbHost := getEnvFirst("MYSQL_HOST", "DB_HOST")
	dbPort := getEnvFirst("MYSQL_PORT", "DB_PORT")
	instanceConnectionName := strings.TrimSpace(os.Getenv("INSTANCE_CONNECTION_NAME"))

	if dbPort == "" {
		dbPort = "3306"
	}

	var dsn string
	if instanceConnectionName != "" {
		dsn = fmt.Sprintf(
			"%s:%s@unix(/cloudsql/%s)/%s?parseTime=true&loc=UTC&charset=utf8mb4&collation=utf8mb4_0900_ai_ci",
			dbUser, dbPwd, instanceConnectionName, dbName,
		)
	} else {
		if dbHost == "" {
			dbHost = "127.0.0.1"
		}
		tlsParam := ""
		if ok, err := registerCustomTLSIfPresent(); err != nil {
			return nil, fmt.Errorf("register custom tls: %w", err)
		} else if ok {
			tlsParam = "&tls=custom"
		}
		addr := dbHost
		if _, _, splitErr := net.SplitHostPort(dbHost); splitErr != nil {
			addr = net.JoinHostPort(dbHost, dbPort)
		}
		dsn = fmt.Sprintf(
			"%s:%s@tcp(%s)/%s?parseTime=true&loc=UTC&charset=utf8mb4&collation=utf8mb4_0900_ai_ci%s",
			dbUser, dbPwd, addr, dbName, tlsParam,
		)
	}

	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(5 * time.Minute)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func getEnvFirst(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func registerCustomTLSIfPresent() (bool, error) {
	caBytes, err := os.ReadFile("certs/server-ca.pem")
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	rootCertPool := x509.NewCertPool()
	if ok := rootCertPool.AppendCertsFromPEM(caBytes); !ok {
		return false, fmt.Errorf("failed to append server-ca.pem")
	}

	tlsConfig := &tls.Config{
		RootCAs:            rootCertPool,
		InsecureSkipVerify: true,
	}

	if cert, certErr := tls.LoadX509KeyPair("certs/client-cert.pem", "certs/client-key.pem"); certErr == nil {
		tlsConfig.Certificates = []tls.Certificate{cert}
	}

	if err := mysql.RegisterTLSConfig("custom", tlsConfig); err != nil {
		return false, err
	}
	return true, nil
}