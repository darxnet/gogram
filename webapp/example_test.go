package webapp_test

import (
	"errors"
	"fmt"

	"github.com/darxnet/gogram/webapp"
)

// The backend receives Telegram.WebApp.initData from the page (here a fixed
// sample signed with a test token) and trusts the user only after Validate.
// A real handler passes a maxAge such as time.Hour; the sample is old, so
// this one passes 0 to skip the age check.
func ExampleValidate() {
	data, err := webapp.Validate(knownInitData, testToken, 0)
	if err != nil {
		fmt.Println("rejected:", err)
		return
	}

	fmt.Println(data.User.ID, data.User.FirstName, data.QueryID)

	_, err = webapp.Validate(knownInitData, "654321:OTHER", 0)
	fmt.Println(errors.Is(err, webapp.ErrInvalid))

	// Output:
	// 279058397 Vladislav AAHdF6IQAAAAAN0XohDhrOrc
	// true
}
