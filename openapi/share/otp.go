package share

import (
	"context"
	"fmt"
	"time"

	"github.com/yaoapp/yao/modules/share"
	"github.com/yaoapp/yao/openapi/otp"
)

type otpTokenStore struct{}

// NewOTPTokenStore adapts the existing OTP service as the share token store.
func NewOTPTokenStore() share.TokenStore { return &otpTokenStore{} }

func (s *otpTokenStore) Create(ctx context.Context, req share.TokenRequest) (string, error) {
	if otp.OTP == nil {
		return "", fmt.Errorf("OTP service is not initialized")
	}
	expiresIn := int(time.Until(req.ExpiresAt).Seconds())
	if expiresIn <= 0 {
		return "", fmt.Errorf("share expiration must be in the future")
	}
	return otp.OTP.Create(&otp.GenerateParams{
		Purpose:   otp.PurposeShare,
		UserID:    req.UserID,
		TeamID:    req.TeamID,
		Redirect:  req.ShareID,
		ExpiresIn: expiresIn,
		Consume:   false,
	})
}

func (s *otpTokenStore) Resolve(ctx context.Context, code string) (string, error) {
	if otp.OTP == nil {
		return "", fmt.Errorf("OTP service is not initialized")
	}
	payload, err := otp.OTP.Verify(code)
	if err != nil {
		return "", err
	}
	if payload.Purpose != otp.PurposeShare || payload.Redirect == "" {
		return "", fmt.Errorf("not a share token")
	}
	return payload.Redirect, nil
}

func (s *otpTokenStore) Revoke(ctx context.Context, code string) error {
	if otp.OTP == nil || code == "" {
		return nil
	}
	return otp.OTP.Revoke(code)
}
