package user

import (
	"fmt"
	"time"

	"github.com/vmihailenco/msgpack"
)

type Level uint8

const (
	JWTExpirationTime         = time.Hour * 24 * 10 // 10 days
	LevelStringAdmin   string = "admin"
	LevelStringRegular string = "regular"
	LevelRegular       Level  = 0
	LevelAdmin         Level  = 1
)

type View struct {
	ID            string             `json:"id"`
	Username      string             `json:"username"`
	Email         string             `json:"email"`
	Password      string             `json:"password"`
	UserLevel     string             `json:"user_level"`
	Favorites     *PersonalFavorites `json:"favorites"`
	LastLoginTime string             `json:"lastLoginTime"`
	IsSavedPlans  bool               `json:"IsSavedPlans"`
}

type Credential struct {
	Username  string `json:"username"`
	Password  string `json:"password"`
	Email     string `json:"email"`
	WithOAuth bool   `json:"withOAuth"`
}

type PasswordResetRequest struct {
	Email            string `json:"email"`
	VerificationCode string `json:"code"`
	NewPassword      string `json:"new_password"`
}

// View, Credential and PasswordResetRequest carry a password hash, a plaintext
// password, or a reset code, and log lines print them whole ("user view %+v").
// Each therefore formats itself, for every verb and whether passed by value,
// by pointer or inside another struct, with the secret left out. Only how they
// print changes: JSON and msgpack encoding still carry every field.

// secretMark says whether a secret is set without showing it.
func secretMark(secret string) string {
	if secret == "" {
		return "(none)"
	}
	return "[redacted]"
}

func (v View) Format(f fmt.State, _ rune) {
	_, _ = fmt.Fprintf(f, "user.View{ID:%q Username:%q Email:%q Password:%s UserLevel:%q LastLoginTime:%q IsSavedPlans:%t}",
		v.ID, v.Username, v.Email, secretMark(v.Password), v.UserLevel, v.LastLoginTime, v.IsSavedPlans)
}

func (c Credential) Format(f fmt.State, _ rune) {
	_, _ = fmt.Fprintf(f, "user.Credential{Username:%q Email:%q Password:%s WithOAuth:%t}",
		c.Username, c.Email, secretMark(c.Password), c.WithOAuth)
}

func (r PasswordResetRequest) Format(f fmt.State, _ rune) {
	_, _ = fmt.Fprintf(f, "user.PasswordResetRequest{Email:%q VerificationCode:%s NewPassword:%s}",
		r.Email, secretMark(r.VerificationCode), secretMark(r.NewPassword))
}

type PersonalFavorites struct {
	SearchHistory map[string]LastSearchRecord `json:"searchHistory"`
}

type LastSearchRecord struct {
	Location            string `json:"location"`
	Count               int    `json:"count"`
	LastSearchTimestamp string `json:"lastSearchTimestamp"`
}

func (p *PersonalFavorites) MarshalBinary() ([]byte, error) {
	return msgpack.Marshal(p)
}

func (p *PersonalFavorites) UnmarshalBinary(data []byte) error {
	return msgpack.Unmarshal(data, p)
}

// TravelPlaceView reflect what users see on Front-end result tables
type TravelPlaceView struct {
	ID         string `json:"id"`
	TimePeriod string `json:"time_period"`
	PlaceName  string `json:"place_name"`
	Address    string `json:"address"`
	URL        string `json:"url"`
}

type TravelPlanView struct {
	ID             string            `json:"id"`
	OriginalPlanID string            `json:"original_plan_id"`
	CreatedAt      string            `json:"created_at"`
	TravelDate     string            `json:"travel_date"`
	Destination    string            `json:"destination"`
	Places         []TravelPlaceView `json:"places"`
}

type ByCreatedAt []TravelPlanView

func (plans ByCreatedAt) Len() int { return len(plans) }

func (plans ByCreatedAt) Swap(i, j int) { plans[i], plans[j] = plans[j], plans[i] }

func (plans ByCreatedAt) Less(i, j int) bool {
	createdAtI, _ := time.Parse(time.RFC3339, plans[i].CreatedAt)
	createdAtJ, _ := time.Parse(time.RFC3339, plans[j].CreatedAt)

	return createdAtI.After(createdAtJ)
}
