#!/bin/sh
set -eu

for bucket in zero-devops-artifacts zero-devops-sites; do
  if ! awslocal s3api head-bucket --bucket "$bucket" >/dev/null 2>&1; then
    awslocal s3api create-bucket --bucket "$bucket"
  fi
done

if ! awslocal dynamodb describe-table --table-name zero-devops-releases >/dev/null 2>&1; then
  awslocal dynamodb create-table \
    --table-name zero-devops-releases \
    --attribute-definitions AttributeName=pk,AttributeType=S AttributeName=sk,AttributeType=S \
    --key-schema AttributeName=pk,KeyType=HASH AttributeName=sk,KeyType=RANGE \
    --billing-mode PAY_PER_REQUEST
fi
