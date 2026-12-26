// Package main is the entry point for the worker server.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	"Zero_Devops/worker_server/internal/artifacts"
	"Zero_Devops/worker_server/internal/awsdeployment"
	"Zero_Devops/worker_server/internal/awsdeployment/artifact"
	"Zero_Devops/worker_server/internal/awsdeployment/awsservice/cf"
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

type cloudFrontBindingConfig struct {
	DistributionID string `json:"distribution_id"`
	Hostname       string `json:"hostname"`
	OriginDomain   string `json:"origin_domain"`
	OriginPath     string `json:"origin_path"`
}

func parseCloudFrontBindings(raw string) (map[string]cf.Binding, error) {
	if raw == "" {
		return nil, fmt.Errorf("binding map is required")
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	var input map[string]cloudFrontBindingConfig
	if err := decoder.Decode(&input); err != nil {
		return nil, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("cloudfront bindings must contain one JSON object")
	}
	if len(input) == 0 {
		return nil, fmt.Errorf("cloudfront bindings must not be empty")
	}
	bindings := make(map[string]cf.Binding, len(input))
	for project, binding := range input {
		bindings[project] = cf.Binding{DistributionID: binding.DistributionID, Hostname: binding.Hostname, OriginDomain: binding.OriginDomain,
			OriginPath: binding.OriginPath}
	}
	return bindings, nil
}

func readAWSInt32(key string) (int32, error) {
	value, err := strconv.ParseInt(viper.GetString(key), 10, 32)
	if err != nil {
		return 0, fmt.Errorf("%s must be a 32-bit integer: %w", key, err)
	}
	return int32(value), nil
}

func main() {
	config.LoadConfig()

	baseLogger, err := logger.New(viper.GetString("APP_ENV"))
	if err != nil {
		baseLogger.Warn("logger initialized with non-fatal error", zap.Error(err))
	}
	zap.ReplaceGlobals(baseLogger)
	defer func() { _ = baseLogger.Sync() }()

	staticPublisher, imagePublisher, deploymentCoordinator := configureAWS(baseLogger)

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
	workerUsecase := worker.NewWorkerUsecase(queueClient, depRepo, staticPublisher, imagePublisher, deploymentCoordinator, credentialProvider)
	if err := workerUsecase.StartWorker(baseLogger); err != nil {
		baseLogger.Fatal("worker stopped", zap.Error(err))
	}
}

func configureAWS(baseLogger *zap.Logger) (*artifacts.StaticPublisher, *artifacts.ImagePublisher, *awsdeployment.Coordinator) {
	awsRegion := viper.GetString("AWS_REGION")
	if awsRegion == "" {
		awsRegion = "us-east-1"
	}
	awsEndpoint := viper.GetString("AWS_ENDPOINT_URL")
	if err := config.ValidateEmulatorEndpoint(awsEndpoint); err != nil {
		baseLogger.Fatal("invalid AWS_ENDPOINT_URL", zap.Error(err))
	}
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
	accountID := viper.GetString("AWS_ACCOUNT_ID")
	artifactBucket := viper.GetString("AWS_ARTIFACT_BUCKET")
	if accountID == "" || artifactBucket == "" {
		baseLogger.Fatal("AWS_ACCOUNT_ID and AWS_ARTIFACT_BUCKET are required")
	}
	staticPublisher := artifacts.NewStaticPublisher(client, artifactBucket)
	ecrConfig := ecr.Config{
		AccountID: accountID, Region: awsRegion, RepositoryPrefix: viper.GetString("AWS_ECR_REPOSITORY_PREFIX"),
		RegistryHost: viper.GetString("AWS_ECR_REGISTRY_HOST"), EndpointURL: awsEndpoint,
	}
	publisherRegistry, err := ecr.New(context.Background(), ecrConfig, cfg)
	if err != nil {
		baseLogger.Fatal("failed to initialize trusted ECR publishing registry", zap.Error(err))
	}
	imagePublisher := artifacts.NewImagePublisher(publisherRegistry, nil)
	deploymentSDK := cfg
	profile := strings.TrimSpace(viper.GetString("AWS_DEPLOY_PROFILE"))
	role := viper.GetString("AWS_DEPLOY_ROLE_ARN")
	switch {
	case awsEndpoint != "" && profile != "":
		baseLogger.Fatal("AWS_DEPLOY_PROFILE requires real AWS endpoints")
	case profile != "":
		deploymentSDK, err = awsdeployment.LoadDeploymentProfile(context.Background(), cfg, accountID, role, profile)
	case awsEndpoint == "":
		deploymentSDK, err = awsdeployment.AssumeDeploymentRole(context.Background(), cfg, accountID, role)
	}
	if err != nil {
		baseLogger.Fatal("failed to establish deployment identity", zap.Error(err))
	}
	deploymentRegistry, err := ecr.New(context.Background(), ecrConfig, deploymentSDK)
	if err != nil {
		baseLogger.Fatal("failed to initialize deployment ECR registry", zap.Error(err))
	}
	cloudFrontBindings, err := parseCloudFrontBindings(viper.GetString("AWS_CLOUDFRONT_BINDINGS"))
	if err != nil {
		baseLogger.Fatal("invalid AWS_CLOUDFRONT_BINDINGS", zap.Error(err))
	}
	albPort, err := readAWSInt32("AWS_ALB_PORT")
	if err != nil {
		baseLogger.Fatal("invalid AWS deployment configuration", zap.Error(err))
	}
	ecsPort, err := readAWSInt32("AWS_ECS_CONTAINER_PORT")
	if err != nil {
		baseLogger.Fatal("invalid AWS deployment configuration", zap.Error(err))
	}
	ecsDesiredCount, err := readAWSInt32("AWS_ECS_DESIRED_COUNT")
	if err != nil {
		baseLogger.Fatal("invalid AWS deployment configuration", zap.Error(err))
	}
	deploymentCoordinator, err := awsdeployment.NewAWSCoordinator(context.Background(), awsdeployment.AWSConfig{
		AccountID: accountID, Region: awsRegion, EndpointURL: awsEndpoint, Namespace: viper.GetString("AWS_DEPLOY_NAMESPACE"),
		DynamoDBTable: viper.GetString("AWS_DYNAMODB_TABLE"), ArtifactBucket: artifactBucket,
		ArtifactPrefix: "artifacts", SiteBucket: viper.GetString("AWS_SITE_BUCKET"), SitePrefix: viper.GetString("AWS_SITE_PREFIX"),
		ECRRepositoryPrefix: ecrConfig.RepositoryPrefix, CloudFrontBindings: cloudFrontBindings,
		ListenerARN: viper.GetString("AWS_ALB_LISTENER_ARN"), VPCID: viper.GetString("AWS_VPC_ID"), ALBPrefix: viper.GetString("AWS_ALB_PREFIX"),
		BaseDomain: viper.GetString("AWS_BASE_DOMAIN"), ALBPort: albPort,
		ALBMinPriority: viper.GetInt("AWS_ALB_MIN_PRIORITY"), ALBMaxPriority: viper.GetInt("AWS_ALB_MAX_PRIORITY"),
		ALBPriorityAttempts: viper.GetInt("AWS_ALB_PRIORITY_ATTEMPTS"),
		ECSClusterARN:       viper.GetString("AWS_ECS_CLUSTER_ARN"), ECSExecutionRoleARN: viper.GetString("AWS_ECS_EXECUTION_ROLE_ARN"),
		ECSTaskRoleARN: viper.GetString("AWS_ECS_TASK_ROLE_ARN"), ECSLogGroup: viper.GetString("AWS_ECS_LOG_GROUP"),
		ECSContainer: viper.GetString("AWS_ECS_CONTAINER_NAME"),
		ECSPort:      ecsPort, ECSDesiredCount: ecsDesiredCount,
		ECSSubnets: viper.GetStringSlice("AWS_ECS_SUBNETS"), ECSSecurityGroups: viper.GetStringSlice("AWS_ECS_SECURITY_GROUPS"),
		ECSAssignPublicIP: viper.GetBool("AWS_ECS_ASSIGN_PUBLIC_IP"), ECSEndpointScheme: viper.GetString("AWS_ECS_ENDPOINT_SCHEME"),
		ECSPollInterval: viper.GetDuration("AWS_ECS_POLL_INTERVAL"), ECSStabilityTimeout: viper.GetDuration("AWS_ECS_STABILITY_TIMEOUT"),
		CloudFrontPollInterval: viper.GetDuration("AWS_CLOUDFRONT_POLL_INTERVAL"), CloudFrontTimeout: viper.GetDuration("AWS_CLOUDFRONT_TIMEOUT"),
		StaticRollbackTimeout: viper.GetDuration("AWS_STATIC_ROLLBACK_TIMEOUT"), ListenerLockTimeout: viper.GetDuration("AWS_LISTENER_LOCK_TIMEOUT"),
		ArtifactLimits: artifact.Limits{ArchiveBytes: viper.GetInt64("AWS_ARTIFACT_MAX_BYTES"),
			ExpandedBytes: viper.GetInt64("AWS_ARTIFACT_MAX_EXPANDED_BYTES"), Entries: viper.GetInt("AWS_ARTIFACT_MAX_ENTRIES")},
	}, deploymentSDK, deploymentRegistry)
	if err != nil {
		baseLogger.Fatal("failed to configure AWS deployment service", zap.Error(err))
	}

	return staticPublisher, imagePublisher, deploymentCoordinator
}
