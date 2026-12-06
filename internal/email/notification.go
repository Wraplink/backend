package email

import (
 "context"
 "net/textproto"
 "errors"
)

type notificationError struct { error }
func (notificationError) Permanent() bool { return true }

// SendNotification reuses the configured SMTP transport.
func(s *SMTPSender) SendNotification(ctx context.Context,to,subject,body string)error{
 err:=s.send(ctx,to,subject,body)
 var smtpErr *textproto.Error
 if errors.As(err,&smtpErr)&&smtpErr.Code>=500&&smtpErr.Code<600{return notificationError{err}}
 return err
}
