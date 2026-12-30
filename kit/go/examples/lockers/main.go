// Secrets from Acme's lockers, which have a number and a label.
package main

import fl "github.com/zackpollard/firstline/kit/go"

type lockers struct{}

func ask(c *fl.Call, path string, answer any) error {
	return fl.Fetch(c.Text("address") + path).
		Expect(fl.Or{401: "it refused. Check the token", 404: "it has no locker with this number"}).
		JSON(answer)
}

func (lockers) Check(c *fl.Call) error { return ask(c, "/me", &struct{}{}) }

func (lockers) List(c *fl.Call) ([]fl.StoreKey, error) {
	var all []struct{ Number, Label string }
	err := ask(c, "/lockers", &all)
	var keys []fl.StoreKey
	for _, l := range all {
		keys = append(keys, fl.StoreKey{Key: l.Number, Name: l.Label})
	}
	return keys, err
}

func (lockers) Fetch(c *fl.Call, number string) (string, error) {
	var locker struct{ Secret string }
	err := ask(c, "/lockers/"+number, &locker)
	return locker.Secret, err
}

func init() { fl.ProvideSecretStore("lockers", lockers{}) }

func main() {}
