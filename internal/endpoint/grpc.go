package endpoint

import (
	"regexp"
	"slices"
)

// GRPC finds the method of a gRPC server (google.golang.org/grpc) that a stack works for.
//
// gRPC's code generator writes one function for each method, such as
// shop._Catalog_Search_Handler, and the server calls it for every request. So the first of
// them below the server's own frames is the answer. What the server's middleware
// (interceptors) does is below it too, and counts for the method. If there is none, gRPC
// itself is at work for a request: it looks for the method, or sends the answer.
type GRPC struct{}

const grpcRequest = "google.golang.org/grpc.(*Server).handleStream" // every request comes in here

var (
	grpcMethod = regexp.MustCompile(`\._([^._/]+)_(\w+)_Handler$`)
	// grpcServing matches gRPC's loops over the connections and what comes in on one, and the
	// goroutine that writes the answers.
	grpcServing = regexp.MustCompile(`^google\.golang\.org/grpc(\.\(\*Server\)|/internal/transport\.(NewServerTransport|newHTTP2Server|\(\*http2Server\)))\.`)
)

// Handler implements Finder.
func (GRPC) Handler(frames []string) (string, bool) {
	at := slices.Index(frames, grpcRequest)
	if at < 0 {
		return "", false
	}
	for _, f := range frames[at:] {
		if grpcMethod.MatchString(f) {
			return f, true
		}
	}
	return grpcRequest, true
}

// grpcName returns a method's name as gRPC writes it (Catalog/Search), a plain name for
// gRPC's own work, or "" for any other function.
func grpcName(handler string) string {
	if handler == grpcRequest {
		return "gRPC (finding the method, answering)"
	}
	if m := grpcMethod.FindStringSubmatch(handler); m != nil {
		return m[1] + "/" + m[2]
	}
	return ""
}
