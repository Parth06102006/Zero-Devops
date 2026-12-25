// Package config provides configuration loading for the worker server.
package config

import (
	"os"
	"strings"

	"github.com/spf13/viper"
)

// LoadConfig loads configuration from an optional .env file and system environment
// variables. Docker containers receive configuration through their environment.
func LoadConfig() {
	const (
		defaultArchiveBytes  = 100 << 20
		defaultExpandedBytes = 500 << 20
	)
	for key, value := range map[string]any{
		"AWS_REGION": "us-east-1", "AWS_SITE_PREFIX": "sites",
		"AWS_ECR_REPOSITORY_PREFIX": "apps", "AWS_DEPLOY_NAMESPACE": "zero-devops", "AWS_ALB_PORT": 8080,
		"AWS_ALB_MIN_PRIORITY": 100, "AWS_ALB_MAX_PRIORITY": 50000, "AWS_ALB_PRIORITY_ATTEMPTS": 5,
		"AWS_ECS_CONTAINER_PORT": 8080, "AWS_ECS_DESIRED_COUNT": 1, "AWS_ECS_ENDPOINT_SCHEME": "https",
		"AWS_ECS_POLL_INTERVAL": "10s", "AWS_ECS_STABILITY_TIMEOUT": "10m",
		"AWS_CLOUDFRONT_POLL_INTERVAL": "5s", "AWS_CLOUDFRONT_TIMEOUT": "10m",
		"AWS_STATIC_ROLLBACK_TIMEOUT": "5m", "AWS_LISTENER_LOCK_TIMEOUT": "10s",
		"AWS_ARTIFACT_MAX_BYTES": int64(defaultArchiveBytes), "AWS_ARTIFACT_MAX_EXPANDED_BYTES": int64(defaultExpandedBytes), "AWS_ARTIFACT_MAX_ENTRIES": 10000,
	} {
		viper.SetDefault(key, value)
	}

	// Set up for Environment Variables
	viper.SetConfigFile(".env")
	viper.SetConfigType("env")

	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))

	if err := viper.ReadInConfig(); err != nil && !os.IsNotExist(err) {
		panic("Error reading config file: " + err.Error())
	}

	viper.AutomaticEnv()

	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
}
