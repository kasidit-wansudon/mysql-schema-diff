#!/bin/bash
# init.sh — Scaffold Go project structure for mysql-schema-diff
set -e

MODULE="github.com/kasidit-wansudon/mysql-schema-diff"
echo "Scaffolding $MODULE..."

# Create directory structure
mkdir -p cmd/mysql-schema-diff
mkdir -p internal/core
mkdir -p internal/handler
mkdir -p internal/service
mkdir -p internal/repository
mkdir -p pkg/client
mkdir -p pkg/types
mkdir -p migrations
mkdir -p examples
mkdir -p docs
mkdir -p config

# go.mod
cat > go.mod << EOF
module github.com/kasidit-wansudon/mysql-schema-diff

go 1.22

require (
    github.com/gin-gonic/gin v1.9.1
    github.com/redis/go-redis/v9 v9.3.0
    github.com/jmoiron/sqlx v1.3.5
    go.uber.org/zap v1.26.0
    github.com/spf13/viper v1.18.0
)
EOF

# cmd main.go
cat > cmd/mysql-schema-diff/main.go << 'EOF'
package main

import (
    "fmt"
    "log"
)

// main is the entry point for mysql-schema-diff
func main() {
    fmt.Println("Starting mysql-schema-diff...")
    log.Println("Service initialized")
}
EOF

# config/config.yaml
cat > config/config.yaml << 'EOF'
app:
  name: mysql-schema-diff
  env: development
  port: 8080
database:
  host: localhost
  port: 5432
  name: mysql-schema-diff_db
EOF

# .gitignore
cat > .gitignore << 'EOF'
# Go binaries
/bin/
*.exe
*.test
*.out
# Env
.env
config/local.yaml
# Vendor
/vendor/
EOF

echo "✅ $MODULE scaffold complete!"
echo "Next: go mod tidy && go run ./cmd/mysql-schema-diff"
