package httpx

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"reflect"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/go-playground/validator/v10"
	"github.com/google/uuid"
)

// ValidationDetail identifies one invalid request field.
type ValidationDetail struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

var validate = newValidator()

func newValidator() *validator.Validate {
	v := validator.New(validator.WithRequiredStructEnabled())
	v.RegisterTagNameFunc(func(field reflect.StructField) string {
		name := strings.SplitN(field.Tag.Get("json"), ",", 2)[0]
		if name == "-" || name == "" {
			return field.Name
		}
		return name
	})
	_ = v.RegisterValidation("uuid4", func(fl validator.FieldLevel) bool {
		value := fl.Field().String()
		parsed, err := uuid.Parse(value)
		return err == nil && len(value) == 36 && parsed.Version() == 4 && parsed.Variant() == uuid.RFC4122
	})
	return v
}

// Validate runs struct validation registered on the shared validator.
func Validate(dst any) error {
	return validate.Struct(dst)
}

// DecodeAndValidateJSON decodes exactly one JSON value up to maxBytes, rejects
// unknown fields and trailing data, then validates struct tags. The returned
// error is always a safe *AppError.
func DecodeAndValidateJSON(c *gin.Context, dst any, maxBytes int64) *AppError {
	if maxBytes < 1 {
		maxBytes = 1 << 20
	}
	mediaType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || (mediaType != "application/json" && !strings.HasSuffix(mediaType, "+json")) {
		return UnsupportedMedia()
	}
	if c.Request.ContentLength > maxBytes {
		return PayloadTooLarge()
	}

	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return PayloadTooLarge()
		}
		if errors.Is(err, io.EOF) {
			return BadRequest("Request body must not be empty.")
		}
		return BadRequest("Request body must contain valid JSON with only known fields.")
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return PayloadTooLarge()
		}
		return BadRequest("Request body must contain a single JSON value.")
	}

	if err := validate.Struct(dst); err != nil {
		var invalid *validator.InvalidValidationError
		if errors.As(err, &invalid) {
			return Validation([]ValidationDetail{{Field: "body", Message: "is invalid"}})
		}
		var fieldErrors validator.ValidationErrors
		if errors.As(err, &fieldErrors) {
			return Validation(formatValidationErrors(fieldErrors))
		}
		return BadRequest("Request body is invalid.")
	}
	return nil
}

func formatValidationErrors(fieldErrors validator.ValidationErrors) []ValidationDetail {
	details := make([]ValidationDetail, 0, len(fieldErrors))
	for _, fieldErr := range fieldErrors {
		details = append(details, ValidationDetail{
			Field:   fieldErr.Field(),
			Message: validationMessage(fieldErr),
		})
	}
	sort.Slice(details, func(i, j int) bool { return details[i].Field < details[j].Field })
	return details
}

func validationMessage(fieldErr validator.FieldError) string {
	param := fieldErr.Param()
	switch fieldErr.Tag() {
	case "required":
		return "is required"
	case "email":
		return "must be a valid email address"
	case "uuid", "uuid4":
		return "must be a valid UUID"
	case "min":
		return fmt.Sprintf("must be at least %s characters or items", param)
	case "max":
		return fmt.Sprintf("must be at most %s characters or items", param)
	case "len":
		return fmt.Sprintf("must have length %s", param)
	case "oneof":
		return fmt.Sprintf("must be one of: %s", strings.ReplaceAll(param, " ", ", "))
	case "url":
		return "must be a valid URL"
	case "gte":
		return fmt.Sprintf("must be greater than or equal to %s", param)
	case "gt":
		return fmt.Sprintf("must be greater than %s", param)
	case "lte":
		return fmt.Sprintf("must be less than or equal to %s", param)
	case "lt":
		return fmt.Sprintf("must be less than %s", param)
	case "boolean":
		return "must be true or false"
	default:
		return "is invalid"
	}
}
