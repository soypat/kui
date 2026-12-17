// Package kuidom binds web pages to kui, filling several roles at once, so a UI written for a
// window runs in a browser too, built with GOOS=js GOARCH=wasm:
//   - [Input] translates the events of an HTML element to kui events, and carries out the
//     requests of a UI. While a text input of the UI is edited the browser's own keyboard, input
//     method, clipboard and screen reader work on it. Password managers fill and save its
//     credentials.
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
//		input.Mirror(widgets.TextInput(), credentials[:widgets.Credentials(credentials[:])])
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
// # Passwords
//
// Password managers fill the entries of a UI made as credentials, i.e. with kuiscene's
// WidgetBuilder.Credential, whether or not they are being edited. Passwords are never in what
// Painter paints, only in an <input> of type password for as long as the UI shows their entry.
// Call [Input.Submitted] with the credentials the server accepts, for password managers to save them.
//
// A password filled is in the page and in the program's memory, where any script of the page can
// read it. So serve the page with HTTPS, which browsers require to fill it anyway, and with a
// Content-Security-Policy that allows only your scripts, i.e. script-src 'self' 'wasm-unsafe-eval',
// and no other site to frame the page: frame-ancestors 'none'.
//
// Not handled: shortcuts the browser keeps for itself, i.e. Ctrl+W, and zooming with Ctrl and the
// wheel, which is the browser's. Screen readers are told of the text being edited only.
package kuidom
