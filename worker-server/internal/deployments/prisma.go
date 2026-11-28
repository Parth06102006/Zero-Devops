package deployments

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Limit automatic generation to the stock Prisma JS client and its default output.
// Custom generators and outputs are project-specific, not platform build hooks.
var stockPrismaClient = regexp.MustCompile(`(?m)^generator[\t ]+client[\t ]*\{\s*provider\s*=\s*"prisma-client-js"` +
	`\s*(?:previewFeatures\s*=\s*\[\s*\]\s*)?\}[\t ]*\r?$`)

func prismaSchemaPath(raw json.RawMessage) (string, error) {
	var opts struct{ Schema string }
	if len(raw) != 0 && json.Unmarshal(raw, &opts) != nil {
		return "", nil
	}
	schema := opts.Schema
	if schema == "" {
		schema = "prisma/schema.prisma"
	}
	if !safeBuildPath.MatchString(schema) || filepath.IsAbs(schema) || filepath.Clean(schema) != schema || strings.HasPrefix(schema, "-") {
		return "", errors.New("prisma schema must be a literal app-relative path")
	}
	return schema, nil
}

func classicPrismaRecipe(app string, p *packageJSON, recipe string) (string, error) {
	if p.Dependencies["@prisma/client"] == "" || !hasDep(p, "prisma") || unlockedNPM(app) {
		return recipe, nil
	}
	schema, err := prismaSchemaPath(p.Prisma)
	if err != nil || schema == "" {
		return recipe, err
	}
	path := filepath.Join(app, schema)
	if err := requireContainedPath(app, path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return recipe, nil
		}
		return "", err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	const maxSchemaBytes = 512 << 10
	if !info.Mode().IsRegular() || info.Size() > maxSchemaBytes {
		return recipe, nil
	}
	//nolint:gosec // Fixed app-relative, contained regular schema; never evaluate it on the host.
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	src, err := io.ReadAll(io.LimitReader(f, maxSchemaBytes+1))
	if err != nil {
		return "", err
	}
	if len(src) > maxSchemaBytes || strings.Contains(string(src), "/*") || !stockPrismaClient.Match(src) {
		return recipe, nil
	}
	recipe = strings.ReplaceAll(recipe, "WORKDIR /app\n", "WORKDIR /app\nRUN apk add --no-cache openssl\n")
	const build = "RUN npm run build\n"
	const dist = "COPY --from=builder /app/dist ./dist"
	const generate = "RUN PRISMA_GENERATE_SKIP_AUTOINSTALL=1 ./node_modules/.bin/prisma generate --generator client --schema "
	recipe = strings.Replace(recipe, build, generate+schema+"\n"+build, 1)
	return strings.Replace(recipe, dist, "COPY --from=builder /app/node_modules/.prisma/client ./node_modules/.prisma/client\n"+dist, 1), nil
}
