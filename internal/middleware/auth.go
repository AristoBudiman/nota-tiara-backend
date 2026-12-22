package middleware

import (
	"backend/internal/config"

	"github.com/gofiber/fiber/v2"
	"github.com/golang-jwt/jwt/v4"
)

func Protected(c *fiber.Ctx) error {
	authHeader := c.Get("Authorization")
	if authHeader == "" || len(authHeader) < 8 {
		return c.Status(401).JSON(fiber.Map{"error": "Akses ditolak. Token tidak ada."})
	}
	tokenString := authHeader[7:]
	token, err := jwt.Parse(tokenString, func(token *jwt.Token) (interface{}, error) {
		return config.JwtSecret, nil
	})
	if err != nil || !token.Valid {
		return c.Status(401).JSON(fiber.Map{"error": "Token tidak valid atau sudah kedaluwarsa"})
	}

	// BARU: Ekstrak data diri dan simpan di memori lokal request
	claims := token.Claims.(jwt.MapClaims)
	c.Locals("admin_id", uint(claims["admin_id"].(float64)))
	
	if roleStr, ok := claims["role"].(string); ok {
		c.Locals("role", roleStr)
	}

	if permsIfc, ok := claims["permissions"].([]interface{}); ok {
		var perms []string
		for _, p := range permsIfc {
			perms = append(perms, p.(string))
		}
		c.Locals("permissions", perms)
	}

	return c.Next()
}

// MIDDLEWARE RBAC BARU (Menggunakan Permissions)
func RequirePermission(requiredPermission string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		// Bypass Superadmin (Dewa)
		roleStr, ok := c.Locals("role").(string)
		if ok && roleStr == "Superadmin" {
			return c.Next() // Bypass all
		}

		userPerms, ok := c.Locals("permissions").([]string)
		if !ok {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Akses ditolak. Tidak ada data hak akses.",
			})
		}

		hasAccess := false
		for _, p := range userPerms {
			if p == requiredPermission {
				hasAccess = true
				break
			}
		}

		if !hasAccess {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error": "Akses ditolak. Anda tidak memiliki izin ini (" + requiredPermission + ").",
			})
		}

		return c.Next()
	}
}

// MIDDLEWARE RBAC BARU (Multiple Permissions dengan logika OR)
func RequirePermissionAny(requiredPermissions ...string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		roleStr, ok := c.Locals("role").(string)
		if ok && roleStr == "Superadmin" {
			return c.Next()
		}

		userPerms, ok := c.Locals("permissions").([]string)
		if !ok {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{
				"error": "Akses ditolak. Tidak ada data hak akses.",
			})
		}

		hasAccess := false
		for _, required := range requiredPermissions {
			for _, p := range userPerms {
				if p == required {
					hasAccess = true
					break
				}
			}
			if hasAccess {
				break
			}
		}

		if !hasAccess {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"error": "Anda tidak memiliki satupun hak dari yang dibutuhkan.",
			})
		}
		return c.Next()
	}
}
