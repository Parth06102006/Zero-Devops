// Package main is the entry point for the worker server.
package main

import (
	"context"
	"database/sql"
	"fmt"

	"Zero_Devops/worker_server/internal/artifacts"
	"Zero_Devops/worker_server/internal/awsservice/ecr"
	"Zero_Devops/worker_server/internal/config"
	deploymentRepo "Zero_Devops/worker_server/internal/deployments/repository/pgsql"
	"Zero_Devops/worker_server/internal/githubcredentials"
	"Zero_Devops/worker_server/internal/logger"
	"Zero_Devops/worker_server/internal/queue"
	"Zero_Devops/worker_server/internal/worker"

	"github.com/aws/aws-sdk-go-v2/aws"
	aws_config "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	_ "github.com/lib/pq"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/spf13/viper"
	"go.uber.org/zap"
)

func main() {
	config.LoadConfig()

	baseLogger, err := logger.New(viper.GetString("APP_ENV"))
	if err != nil {
		baseLogger.Warn("logger initialized with non-fatal error", zap.Error(err))
	}
	zap.ReplaceGlobals(baseLogger)
	defer func() { _ = baseLogger.Sync() }()

	awsRegion := viper.GetString("AWS_REGION")
	if awsRegion == "" {
		awsRegion = "us-east-1"
	}
	awsEndpoint := viper.GetString("AWS_ENDPOINT_URL")
	cfg, err := aws_config.LoadDefaultConfig(context.Background(), aws_config.WithRegion(awsRegion))
	if err != nil {
		baseLogger.Fatal("failed to load AWS config", zap.Error(err))
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		if awsEndpoint != "" {
			o.BaseEndpoint = aws.String(awsEndpoint)
			o.UsePathStyle = true
		}
	})
	staticPublisher := artifacts.NewStaticPublisher(client, viper.GetString("AWS_ARTIFACT_BUCKET"))
	ecrRegistry, err := ecr.New(context.Background(), ecr.Config{
		AccountID: viper.GetString("AWS_ACCOUNT_ID"), Region: awsRegion,
		RepositoryPrefix: viper.GetString("AWS_ECR_REPOSITORY_PREFIX"),
		RegistryHost:     viper.GetString("AWS_ECR_REGISTRY_HOST"), EndpointURL: awsEndpoint,
	}, cfg)
	if err != nil {
		baseLogger.Fatal("failed to initialize trusted ECR registry", zap.Error(err))
	}
	imagePublisher := artifacts.NewImagePublisher(ecrRegistry, nil)

	dbHost := viper.GetString("DATABASE_HOST")
	dbPort := viper.GetString("DATABASE_PORT")
	dbUser := viper.GetString("DATABASE_USER")
	dbPass := viper.GetString("DATABASE_PASS")
	dbName := viper.GetString("DATABASE_NAME")

	dsn := fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=disable",
		dbHost, dbPort, dbUser, dbPass, dbName)

	db, err := sql.Open("postgres", dsn)
	if err != nil {
		baseLogger.Fatal("failed to open database", zap.Error(err))
	}
	if err := db.PingContext(context.Background()); err != nil {
		baseLogger.Fatal("failed to ping database", zap.Error(err))
	}
	defer func() {
		if err := db.Close(); err != nil {
			baseLogger.Fatal("failed to close database", zap.Error(err))
		}
	}()

	rmqConn, err := amqp.Dial(viper.GetString("RABBITMQ_CONNECTION_STRING"))
	if err != nil {
		baseLogger.Fatal("failed to connect to RabbitMQ", zap.Error(err))
	}
	defer func() {
		if cerr := rmqConn.Close(); cerr != nil {
			baseLogger.Error("failed to close rabbitmq connection", zap.Error(cerr))
		}
	}()

	rmqCh, err := rmqConn.Channel()
	if err != nil {
		baseLogger.Fatal("failed to open RabbitMQ channel", zap.Error(err))
	}
	defer func() {
		if cerr := rmqCh.Close(); cerr != nil {
			baseLogger.Error("failed to close rabbitmq channel", zap.Error(cerr))
		}
	}()

	// Queue Usecase
	queueClient := queue.NewQueueUsecase(baseLogger, rmqConn, rmqCh)

	if err := queueClient.SetUpQueues(); err != nil {
		baseLogger.Fatal("failed to set up queues", zap.Error(err))
	}

	// Deployment Repository
	depRepo := deploymentRepo.NewPgSQLDeploymentRepository(db)

	credentialProvider, err := githubcredentials.New(
		viper.GetString("SERVER_INTERNAL_URL"),
		viper.GetString("WORKER_INTERNAL_AUTH_TOKEN"),
	)
	if err != nil {
		baseLogger.Fatal("invalid worker credential configuration", zap.Error(err))
	}

	// Worker Usecase
	workerUsecase := worker.NewWorkerUsecase(queueClient, depRepo, staticPublisher, imagePublisher, credentialProvider)
	if err := workerUsecase.StartWorker(baseLogger); err != nil {
		baseLogger.Fatal("worker stopped", zap.Error(err))
	}
}
