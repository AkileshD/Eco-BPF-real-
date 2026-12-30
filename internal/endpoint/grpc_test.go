package endpoint

import "testing"

// Stacks of a real server (gRPC v1.86.0, and the names of v1.60), without what the methods call.
func TestGRPC(t *testing.T) {
	const g, tr, shop = "google.golang.org/grpc.", "google.golang.org/grpc/internal/transport.", "example.com/shop/shop."
	request := []string{"runtime.goexit", g + "(*Server).serveStreams.func2.1", g + "(*Server).handleStream", g + "(*Server).processRPC"}
	in := func(frames ...string) []string { return append(append([]string(nil), request...), frames...) }
	for _, tc := range []struct {
		name    string
		frames  []string
		handler string
		label   string
		serving bool
	}{
		{"a method", in(g+"(*Server).register.(*Server).wrapUnaryHandler.func1", shop+"_Catalog_Search_Handler", "main.(*catalog).Search", "main.work"),
			shop + "_Catalog_Search_Handler", "Catalog/Search", true},
		{"a stream", in(shop+"_Catalog_Watch_Handler", "main.(*catalog).Watch", "main.catalog.Watch", g+"(*serverStream).SendMsg"),
			shop + "_Catalog_Watch_Handler", "Catalog/Watch", true},
		{"middleware", in(shop+"_Cart_Add_Handler", g+"NewServer.chainUnaryServerInterceptors.chainUnaryInterceptors.func1", "main.logged"),
			shop + "_Cart_Add_Handler", "Cart/Add", true},
		{"below the middleware", in(shop+"_Cart_Add_Handler", "main.logged", shop+"_Cart_Add_Handler.func1", "main.cart.Add"),
			shop + "_Cart_Add_Handler", "Cart/Add", true},
		{"an older version", []string{"runtime.goexit", g + "(*Server).serveStreams.func1.1", g + "(*Server).handleStream", g + "(*Server).processUnaryRPC", shop + "_My_Service_Get_Handler"},
			shop + "_My_Service_Get_Handler", "My/Service_Get", true}, // the name doesn't show where the method begins
		{"the answer", in(g+"(*Server).sendResponse", "syscall.write"), g + "(*Server).handleStream", "gRPC (finding the method, answering)", true},
		{"reading a connection", []string{"runtime.goexit", g + "(*Server).handleRawConn.func1", g + "(*Server).serveStreams", tr + "(*http2Server).HandleStreams"}, "", "", true},
		{"writing to it", []string{"runtime.goexit", tr + "NewServerTransport.func3", tr + "(*loopyWriter).run"}, "", "", true},
		{"a client", []string{"runtime.goexit", tr + "NewHTTP2Client.func6", tr + "(*loopyWriter).run"}, "", "", false},
		{"a background goroutine", []string{"runtime.goexit", "main.(*catalog).refresh", shop + "_Catalog_Search_Handler"}, "", "", false},
		{"gRPC behind net/http", append(append([]string(nil), serve...), g+"(*Server).ServeHTTP", tr+"(*serverHandlerTransport).HandleStreams"),
			g + "(*Server).ServeHTTP", "grpc.(*Server).ServeHTTP", true},
	} {
		got, ok := Default.Handler(tc.frames)
		if got != tc.handler || ok != (tc.handler != "") || Label(got) != tc.label {
			t.Errorf("%s: %q (%s), want %q (%s)", tc.name, got, Label(got), tc.handler, tc.label)
		}
		serving := false
		for _, f := range tc.frames {
			serving = serving || Serving(f)
		}
		if serving != tc.serving {
			t.Errorf("%s: part of serving is %v, want %v", tc.name, serving, tc.serving)
		}
	}
}
