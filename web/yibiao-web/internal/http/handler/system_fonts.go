package handler

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/labstack/echo/v4"

	"github.com/patrick/yibiao-web/internal/http/httpx"
)

// ListSystemFonts lists families available to the server's document renderer.
func (c *Config) ListSystemFonts(e echo.Context) error {
	ctx, cancel := context.WithTimeout(e.Request().Context(), 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "fc-list", "--format", "%{family}\\n").Output()
	if err != nil {
		return httpx.Fail(e, "SYSTEM_FONTS_UNAVAILABLE", "暂时无法读取服务器字体")
	}
	return httpx.OK(e, parseFontFamilies(string(output)))
}

func parseFontFamilies(output string) []string {
	seen := make(map[string]bool)
	families := make([]string, 0)
	for line := range strings.SplitSeq(output, "\n") {
		for family := range strings.SplitSeq(line, ",") {
			family = strings.TrimSpace(family)
			if family != "" && !seen[family] {
				seen[family] = true
				families = append(families, family)
			}
		}
	}
	slices.Sort(families)
	return families
}
