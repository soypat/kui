// Package kuidom binds web pages to kui, filling several roles at once, so a UI written for a
// window runs in a browser too, built with GOOS=js GOARCH=wasm:
//   - [Input] translates the events of an HTML element to kui events, and carries out the
//     requests of a UI. While a text input of the UI is edited the browser's own keyboard, input
//     method, clipboard and screen reader work on it.
//   - [Painter] paints kui draw lists with HTML elements.
//   - [Fonts] measures text for layouts, and tells Painter how to draw it.
//
// Layouts are those of a window, to the pixel: text is measured with the advances and line
// heights of kuilefevre's faces, and painted stretched to them. Painter needs no graphics
// context, but any painter of a <canvas> pairs with Input: give Input the parent of the canvas,
// since it adds an element of its own to the one it is given.
//
// The main loop of a program is that of a window:
//
//	for {
//		n := queue.DrainEvents(events)
//		scene.Step(now(), events[:n], &queue)
//		input.Apply(scene.Requests())
//		// Handle scene.Events().
//		input.Mirror(widgets.TextInput())
//		if scene.NeedsPaint() && input.Frame() {
//			list.Clear()
//			scene.Paint(&list)
//			painter.Paint(&list)
//		}
//		input.Wait(scene.NextDeadline())
//	}
//
// Go runs the goroutines that a browser event woke before returning to the browser. So the loop
// runs inside of the event, where browsers let a page open the keyboard of a phone or write to
// the clipboard, as long as nothing but [Input.Wait] blocks it.
//
// Not handled: shortcuts the browser keeps for itself, i.e. Ctrl+W, and zooming with Ctrl and the
// wheel, which is the browser's. Screen readers are told of the text being edited only.
package kuidom
