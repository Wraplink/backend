package email

import (
 "bufio"
 "context"
 "fmt"
 "net"
 "time"
	"net/mail"
	"regexp"
	"strings"
	"testing"
)

func TestNewSMTPSenderValidation(t *testing.T) {
 base:=SMTPConfig{Host:"smtp.gmail.com",Port:587,From:"no-reply@example.com",FrontendURL:"https://example.com"}
 if _,err:=NewSMTPSender(base);err!=nil {t.Fatalf("valid SMTP configuration rejected: %v",err)}
 cases:=[]struct{name string;edit func(*SMTPConfig)}{
  {"missing host",func(c *SMTPConfig){c.Host=""}},
  {"invalid port",func(c *SMTPConfig){c.Port=0}},
  {"invalid sender",func(c *SMTPConfig){c.From="not-an-email"}},
  {"missing frontend",func(c *SMTPConfig){c.FrontendURL=""}},
  {"username without password",func(c *SMTPConfig){c.Username="user@example.com"}},
 }
 for _,tc:=range cases {t.Run(tc.name,func(t *testing.T){
  c:=base;tc.edit(&c)
  if _,err:=NewSMTPSender(c);err==nil {t.Fatal("expected SMTP validation error")}
 })}
}

func TestBuildSMTPMessageHeaders(t *testing.T) {
	from := &mail.Address{Address: "no-reply@wraplink.ir"}
	to := &mail.Address{Address: "user@example.com"}
	messageIDFormat := regexp.MustCompile(`^<[0-9a-f]{32}@wraplink\.ir>$`)
	lastID := ""

	for i := 0; i < 2; i++ {
		message, err := buildSMTPMessage(from, to, "Verify your WrapLink email", "Test body")
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := mail.ReadMessage(strings.NewReader(message))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parsed.Header.Date(); err != nil {
			t.Fatalf("invalid or missing Date: %v", err)
		}
		id := parsed.Header.Get("Message-ID")
		if !messageIDFormat.MatchString(id) || id == lastID {
			t.Fatalf("expected a unique sender-domain Message-ID, got %q", id)
		}
		lastID = id
	}
}

func TestSMTPAcceptanceBeforeQuit(t *testing.T) {
 for _,tc:=range []struct{name,reply string;wantError bool}{
 {"accepted then disconnected","250 queued",false},
 {"rejected DATA","550 rejected",true},
 }{
 t.Run(tc.name,func(t *testing.T){
 listener,err:=net.Listen("tcp","127.0.0.1:0");if err!=nil{t.Fatal(err)}
 defer listener.Close()
 done:=make(chan error,1)
 go func(){
 conn,err:=listener.Accept();if err!=nil{done<-err;return}
 defer conn.Close()
 conn.SetDeadline(time.Now().Add(5*time.Second))
 r:=bufio.NewReader(conn)
 reply:=func(s string)error{_,err:=fmt.Fprintf(conn,"%s\r\n",s);return err}
 if err=reply("220 test SMTP");err!=nil{done<-err;return}
 for _,step:=range []struct{prefix,response string}{{"EHLO ","250 localhost"},{"MAIL FROM:","250 OK"},{"RCPT TO:","250 OK"},{"DATA","354 continue"}}{
 line,e:=r.ReadString('\n');if e!=nil||!strings.HasPrefix(line,step.prefix){done<-fmt.Errorf("expected %s: %q %v",step.prefix,line,e);return}
 if e=reply(step.response);e!=nil{done<-e;return}
 }
 for {line,e:=r.ReadString('\n');if e!=nil{done<-e;return};if line==".\r\n"{break}}
 done<-reply(tc.reply)
 // Close without acknowledging QUIT.
 }()
 // Direct construction is confined to this loopback test; production
 // configuration still enforces the internal-relay plaintext restriction.
 sender:=&SMTPSender{config:SMTPConfig{Host:"127.0.0.1",Port:listener.Addr().(*net.TCPAddr).Port,From:"no-reply@example.com",AllowPlaintextInternal:true}}
 ctx,cancel:=context.WithTimeout(context.Background(),5*time.Second);defer cancel()
 err=sender.send(ctx,"user@example.com","test","body")
 if (err!=nil)!=tc.wantError{t.Fatalf("send error=%v wantError=%v",err,tc.wantError)}
 if err=<-done;err!=nil{t.Fatal(err)}
 })
 }
}
