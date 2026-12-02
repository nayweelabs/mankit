// Command folders prints whether its build is a release and where home puts the org's folders and those of the product acme, and where acme's config folder moves from, for home's tests.
package main

import (
	"fmt"

	"go.naywee.com/mankit/v5/build"
	"go.naywee.com/mankit/v5/home"
)

func main() {
	config, _ := home.Product("acme")
	data, _ := home.ProductData("acme")
	org, _ := home.Dir()
	own, _ := home.OrgDir()
	mark, _ := home.MigratedMark("acme", "config.yaml")
	moves, _ := home.Moves("acme")
	oldOwn, _ := home.OldOrgDir()
	fmt.Println(build.Released())
	fmt.Println(config)
	fmt.Println(data)
	fmt.Println(org)
	fmt.Println(own)
	fmt.Println(mark)
	fmt.Println(home.ID(home.Folder("acme")))
	fmt.Println(moves[0].From)
	fmt.Println(moves[0].To)
	fmt.Println(oldOwn)
}
