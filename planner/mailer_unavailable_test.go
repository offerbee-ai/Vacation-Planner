package planner

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/weihesdlegend/Vacation-planner/test/redis_client_mocks"
	"github.com/weihesdlegend/Vacation-planner/user"
)

// Only production and testing set up a mailer (MyPlanner.Init), so on staging
// and development p.Mailer is nil while the password-reset route is still
// registered. This pins that the route answers 503 instead of dereferencing
// the nil mailer. (The admin announce route needs no such guard: Broadcast
// refuses by environment before it touches the mailer.)

// serveWithoutMailer runs one request through a router that has no recovery
// middleware, so a handler panic surfaces here as a test failure rather than
// as a 500.
func serveWithoutMailer(t *testing.T, register func(*gin.Engine, *MyPlanner), req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	p := &MyPlanner{RedisClient: redis_client_mocks.RedisClient, Environment: StagingEnvironment}
	router := gin.New()
	register(router, p)

	w := httptest.NewRecorder()
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("handler panicked without a mailer: %v", r)
			}
		}()
		router.ServeHTTP(w, req)
	}()
	return w
}

func createMailerTestUser(t *testing.T, name, level string) user.View {
	t.Helper()
	view, err := redis_client_mocks.RedisClient.CreateUser(
		redis_client_mocks.RedisContext,
		user.View{Username: name, Email: name + "@example.com", Password: "pwd", UserLevel: level},
		false,
	)
	if err != nil {
		t.Fatalf("failed to create test user: %v", err)
	}
	return view
}

func TestPasswordResetWithoutMailerAnswersUnavailable(t *testing.T) {
	view := createMailerTestUser(t, "no_mailer_reset", user.LevelStringRegular)

	req := httptest.NewRequest(http.MethodGet, "/v1/send-password-reset-email?email="+view.Email, nil)
	w := serveWithoutMailer(t, func(r *gin.Engine, p *MyPlanner) {
		r.GET("/v1/send-password-reset-email", p.resetPasswordHandler)
	}, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d (%s), want 503", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "staging") {
		t.Errorf("body %q does not name the environment that has no email", w.Body.String())
	}
}
