package sample

import "github.com/Tuhis/apps-platform/publisher/internal/console"

func init() {
	add("go-back", &console.GoBack{Frame: frame("Go back to version 11", "apps"), App: "plant-diary", Version: 11, Deployed: daysAgo(3), Kept: 12})
	del := func(name string, d console.Delete) {
		d.Frame = frame("Delete plant-diary", "apps")
		d.App = "plant-diary"
		add(name, &d)
	}
	del("delete", console.Delete{Data: true, Keeps: "212 MB"})
	del("delete-wrong-name", console.Delete{Data: true, Keeps: "212 MB", Wrong: true})
	del("delete-app-server-away", console.Delete{Data: true, Keeps: "212 MB", Age: "3 hours"})
	del("delete-size-unknown", console.Delete{Data: true})
	del("delete-without-data", console.Delete{})
	awful := frame(Awful, "apps")
	awful.User = Awful
	add("awful-go-back", &console.GoBack{Frame: awful, App: Awful, Version: 2147483647, Deployed: noon, Kept: 2147483646})
	add("awful-delete", &console.Delete{Frame: awful, App: Awful, Data: true, Keeps: Awful, Age: Awful, Wrong: true})
}
