// File: main.go
package main

import (
	"context"
	"crypto/tls"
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
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	_ = godotenv.Load()

	// シグナルは起動処理より前に受け付ける。起動中の SIGTERM でも
	// defer した後片付け（DB クローズ等）が走るようにするため。
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	db, err := initDB()
	if err != nil {
		return fmt.Errorf("DB Connection Error: %w", err)
	}
	defer db.Close()

	corsMW := middleware.NewCORSFromEnv()
	authMW, err := middleware.NewAuthMiddlewareFromEnv()
	if err != nil {
		return fmt.Errorf("Auth Middleware Setup Error: %w", err)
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
			return fmt.Errorf("GCS Storage Setup Error: %w", gcsErr)
		}
		defer gcsStorage.Close()
		imageStorage = gcsStorage
		log.Printf("ImageStorage: Google Cloud Storage (bucket=%s)", bucket)
	} else {
		localStorage, err = repository.NewLocalImageStorage("./uploads", "/api/v1/uploads/files")
		if err != nil {
			return fmt.Errorf("Local Storage Setup Error: %w", err)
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
	eventsRepo := repository.NewEventsRepository(db)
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
	eventsService := service.NewEventsService(eventsRepo)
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
	eventsHandler := handler.NewEventsHandler(eventsService)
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
			middleware.WriteError(w, http.StatusServiceUnavailable, model.ErrCodeServiceUnavailable, "データベースに接続できません。", nil)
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

		// イベント（公開）
		r.Get("/events", eventsHandler.ListEvents)
		r.Get("/events/{eventId}", eventsHandler.GetEventDetail)

		// 任意認証エンドポイント
		r.With(authMW.OptionalAuth).Get("/items", itemHandler.List)
		r.With(authMW.OptionalAuth).Get("/items/{itemId}", itemHandler.GetDetail)
		r.With(authMW.OptionalAuth).Post("/internal/search/reindex", itemHandler.Reindex)

		// 内部スケジューラ用（X-Scheduler-Secret 検証）
		r.Post("/internal/agents/tick", agentHandler.Tick)

		// 認証必須エンドポイント
		r.Group(func(r chi.Router) {
			r.Use(authMW.RequireAuth)

			// 認証・プロフィール・画像アップロード
			r.Post("/auth/logout", authHandler.Logout)
			r.Get("/me", userHandler.GetMe)
			r.Patch("/me/profile", userHandler.UpdateMyProfile)
			r.Post("/uploads/images", uploadHandler.UploadImage)

			// ポイント・ウォレット履歴・招待コード・購入プレビュー
			r.Get("/me/points", eventsHandler.GetPointsSummary)
			r.Get("/me/wallet-transactions", eventsHandler.ListMyWalletTransactions)
			r.Get("/me/referrals", eventsHandler.GetMyReferrals)
			r.Post("/orders/preview", orderHandler.Preview)

			// 商品・出品者セール・取引・評価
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

			// コメント・いいね・ウィッシュリスト・交渉・通知
			r.Post("/items/{itemId}/comments", socialHandler.CreateComment)
			r.Delete("/items/{itemId}/comments/{commentId}", socialHandler.DeleteComment)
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

			// AI単一窓口・サイズ推定・AI設定
			r.Get("/ai/settings", aiHandler.GetSettings)
			r.Patch("/ai/settings", aiHandler.UpdateSettings)
			r.Get("/ai/sessions", aiHandler.ListSessions)
			r.Get("/ai/sessions/{sessionId}/messages", aiHandler.ListSessionMessages)
			r.Delete("/ai/sessions/{sessionId}/messages/{messageId}", aiHandler.DeleteMessage)
			r.Delete("/ai/sessions/{sessionId}", aiHandler.DeleteSession)
			r.Post("/ai/estimate-size", aiHandler.EstimateSize)
			r.Post("/ai/chat", aiHandler.Chat)

			// 自律エージェント
			r.Get("/agents/tasks", agentHandler.ListTasks)
			r.Post("/agents/tasks", agentHandler.CreateTask)
			r.Patch("/agents/tasks/{taskId}", agentHandler.UpdateTask)
			r.Delete("/agents/tasks/{taskId}", agentHandler.DeleteTask)
			r.Get("/agents/tasks/{taskId}/logs", agentHandler.ListLogs)
			r.Post("/agents/tasks/{taskId}/run", agentHandler.RunTask)

			// 運営への連絡（/support/tickets が正本、/support/inquiries はエイリアス）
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

	// 正規プレフィックスは /api/v1。/api は互換エイリアスとして
	// 同じハンドラをマウントする（Vercel リライト経由のアクセスや
	// 検証スクリプトが使用）。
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

	serverErr := make(chan error, 1)
	go func() {
		log.Printf("Hermes backend listening on :%s", port)
		serverErr <- srv.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
	case err := <-serverErr:
		if err != nil && err != http.ErrServerClosed {
			return fmt.Errorf("HTTP server error: %w", err)
		}
		return nil
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("Graceful shutdown error: %v", err)
	}
	return nil
}

func initDB() (*sql.DB, error) {
	dbUser := getEnv("MYSQL_USER")
	dbPwd := getEnv("MYSQL_PWD")
	dbName := getEnv("MYSQL_DATABASE")
	dbHost := getEnv("MYSQL_HOST")
	dbPort := getEnv("MYSQL_PORT")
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

// getEnv は環境変数を前後の空白を取り除いて返す（未設定なら空文字列）。
func getEnv(key string) string {
	return strings.TrimSpace(os.Getenv(key))
}

func registerCustomTLSIfPresent() (bool, error) {
	caBytes, err := os.ReadFile("certs/server-ca.pem")
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	// この経路（TCP 直結時のみ使用）では証明書検証を行わない。
	// server-ca.pem の存在自体を「カスタム TLS を使う」合図として扱い、
	// 中身は読むが検証には使わない。本番は Cloud SQL ソケット接続で
	// この経路自体を通らない。
	_ = caBytes

	tlsConfig := &tls.Config{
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