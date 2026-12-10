// Package worker serves the protocol of `retro worker`, which the Elixir
// daemon (retrospectrumd) uses for all work on data.
//
// The worker reads requests from stdin. It writes responses to stdout and
// diagnostics to stderr. Requests and responses consist of a 4-byte
// big-endian length, followed by that number of bytes of UTF-8 JSON
// (Erlang's {:packet, 4} framing). The responses can arrive in any order,
// because the worker runs requests concurrently. Therefore, each response
// contains the request_id of its request. The protocol is
// specified in docs/PROTOCOL.md.
package worker

// This file contains the transport. The operations are in operations.go.
// The types of their results are in results.go.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"retrospectrum/internal/config"
	"retrospectrum/internal/suggest"
)

const (
	// MaximumMessageBytes is the largest size of a request that the worker
	// reads. The worker does not limit the size of its responses.
	MaximumMessageBytes = 64 << 20
	// lengthPrefixBytes is the size of the big-endian length before every
	// message.
	lengthPrefixBytes = 4
)

// ErrorKind is the kind of error in a failed response. The kind is one of
// the fixed names below. The message is a sentence for people.
type ErrorKind string

// These constants are the error kinds of failed responses.
const (
	KindMalformedRequest       ErrorKind = "malformed_request"
	KindUnknownOperation       ErrorKind = "unknown_operation"
	KindInvalidArguments       ErrorKind = "invalid_arguments"
	KindConfigurationNotLoaded ErrorKind = "configuration_not_loaded"
	KindConfigurationInvalid   ErrorKind = "configuration_invalid"
	KindRoundFailed            ErrorKind = "round_failed"
	KindInternalError          ErrorKind = "internal_error"
)

// Server serves one connection. A connection consists of an input stream
// and an output stream, such as stdin and stdout.
type Server struct {
	input   io.Reader
	output  io.Writer
	log     io.Writer
	version string

	// writeMutex is locked while a response is written. The lock prevents
	// interleaved responses to concurrent requests.
	writeMutex sync.Mutex
	// configurationMutex is locked whenever configuration is read or
	// replaced. configuration.load can replace the configuration while other
	// operations read it.
	configurationMutex sync.RWMutex
	configuration      *config.Configuration
	// running counts the requests that are still running. Serve waits for
	// them before it returns.
	running sync.WaitGroup
}

// NewServer creates a server. version is the worker version in the result
// of worker.describe.
func NewServer(input io.Reader, output io.Writer, log io.Writer, version string) *Server {
	server := &Server{
		input:   input,
		output:  output,
		log:     log,
		version: version,
	}
	return server
}

// requestEnvelope is one request as the daemon sends it.
type requestEnvelope struct {
	RequestID uint64          `json:"request_id"`
	Operation string          `json:"operation"`
	Arguments json.RawMessage `json:"arguments"`
}

// errorBody is the error of a failed response.
type errorBody struct {
	Kind    ErrorKind `json:"kind"`
	Message string    `json:"message"`
}

// responseEnvelope is one response. It has a result if the request
// succeeded and an error if it did not.
type responseEnvelope struct {
	RequestID uint64     `json:"request_id"`
	Succeeded bool       `json:"succeeded"`
	Result    any        `json:"result,omitempty"`
	Error     *errorBody `json:"error,omitempty"`
}

// operationError is the error of a failed operation. It contains the kind
// and the message of the error in the response.
type operationError struct {
	kind    ErrorKind
	message string
}

// newOperationError creates an operation error with a message formatted by
// fmt.Sprintf.
func newOperationError(kind ErrorKind, format string, arguments ...any) *operationError {
	return &operationError{kind: kind, message: fmt.Sprintf(format, arguments...)}
}

// errInputEnded is returned by readRequestPayload when the input ends
// between two requests. That is the normal end of a session.
var errInputEnded = errors.New("the input ended")

// Serve responds to requests until the input ends or a request is badly
// framed. It returns an error after a badly framed request, because the
// stream cannot be read past it. It waits for the requests that are still
// running before it returns.
func (server *Server) Serve(ctx context.Context) error {
	defer server.running.Wait()
	reader := bufio.NewReader(server.input)
	for {
		payload, err := readRequestPayload(reader)
		if errors.Is(err, errInputEnded) {
			return nil
		}
		if err != nil {
			return err
		}
		var request requestEnvelope
		err = json.Unmarshal(payload, &request)
		if err != nil || request.Operation == "" {
			server.respondToMalformedRequest(request.RequestID, err)
			continue
		}
		server.running.Add(1)
		go func() {
			defer server.running.Done()
			server.handle(ctx, request)
		}()
	}
}

// readRequestPayload reads the length prefix of one request, followed by
// its JSON payload. It returns errInputEnded when the input ends before a
// length prefix starts.
func readRequestPayload(reader io.Reader) ([]byte, error) {
	var lengthPrefix [lengthPrefixBytes]byte
	_, err := io.ReadFull(reader, lengthPrefix[:])
	if errors.Is(err, io.EOF) {
		return nil, errInputEnded
	}
	if err != nil {
		return nil, fmt.Errorf("reading the length of a request: %w", err)
	}
	payloadBytes := binary.BigEndian.Uint32(lengthPrefix[:])
	if payloadBytes > MaximumMessageBytes {
		return nil, fmt.Errorf("request of %d bytes is larger than the limit of %d bytes", payloadBytes, MaximumMessageBytes)
	}
	payload := make([]byte, payloadBytes)
	_, err = io.ReadFull(reader, payload)
	if err != nil {
		return nil, fmt.Errorf("reading a %d-byte request: %w", payloadBytes, err)
	}
	return payload, nil
}

// respondToMalformedRequest responds to a payload that is not a valid
// request. The response contains the request_id of the payload if it could
// be decoded, or 0 otherwise.
func (server *Server) respondToMalformedRequest(requestID uint64, decodeError error) {
	reason := "missing operation"
	if decodeError != nil {
		reason = decodeError.Error()
	}
	message := `request does not have the form {"request_id":N,"operation":"...","arguments":{...}}: ` + reason
	server.respondWithError(requestID, KindMalformedRequest, message)
}

func (server *Server) respondWithError(requestID uint64, kind ErrorKind, message string) {
	response := responseEnvelope{
		RequestID: requestID,
		Error:     &errorBody{Kind: kind, Message: message},
	}
	server.respond(response)
}

// respond writes the length prefix and the payload of one response in a
// single write.
func (server *Server) respond(response responseEnvelope) {
	payload, err := json.Marshal(response)
	if err != nil {
		encodingFailure := responseEnvelope{
			RequestID: response.RequestID,
			Error:     &errorBody{Kind: KindInternalError, Message: "encoding the result: " + err.Error()},
		}
		// The error of json.Marshal is ignored, because encoding cannot fail
		// for an envelope that contains only a number, a boolean and two
		// strings.
		payload, _ = json.Marshal(encodingFailure)
	}
	var lengthPrefix [lengthPrefixBytes]byte
	binary.BigEndian.PutUint32(lengthPrefix[:], uint32(len(payload)))
	server.writeMutex.Lock()
	defer server.writeMutex.Unlock()
	_, err = server.output.Write(append(lengthPrefix[:], payload...))
	if err != nil {
		fmt.Fprintf(server.log, "retro worker: writing the response to request %d: %v\n", response.RequestID, err)
	}
}

// handle runs the operation of a request and sends the response.
func (server *Server) handle(ctx context.Context, request requestEnvelope) {
	defer server.recoverFromCrash(request)
	requested, isKnown := findOperation(request.Operation)
	if !isKnown {
		names := operationNames()
		message := fmt.Sprintf("unknown operation %q%s (the known operations are %s)",
			request.Operation, suggest.DidYouMean(request.Operation, names), strings.Join(names, ", "))
		server.respondWithError(request.RequestID, KindUnknownOperation, message)
		return
	}
	result, failure := requested.run(ctx, server, request.Arguments)
	if failure != nil {
		server.respondWithError(request.RequestID, failure.kind, failure.message)
		return
	}
	server.respond(responseEnvelope{RequestID: request.RequestID, Succeeded: true, Result: result})
}

// recoverFromCrash is deferred by handle. It responds to the request with
// an internal error if the operation panics. Therefore, a broken operation
// does not end the session.
func (server *Server) recoverFromCrash(request requestEnvelope) {
	recovered := recover()
	if recovered == nil {
		return
	}
	message := fmt.Sprintf("operation %s crashed: %v", request.Operation, recovered)
	server.respondWithError(request.RequestID, KindInternalError, message)
}

// decodeArguments decodes the arguments of a request into the value that
// into points to. It rejects unknown fields. Therefore, misspelled
// arguments cause an error instead of being ignored. Missing or null
// arguments are decoded as {}.
func decodeArguments(rawArguments json.RawMessage, into any) *operationError {
	trimmedArguments := bytes.TrimSpace(rawArguments)
	if len(trimmedArguments) == 0 || string(trimmedArguments) == "null" {
		rawArguments = []byte("{}")
	}
	decoder := json.NewDecoder(bytes.NewReader(rawArguments))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(into)
	if err != nil {
		return newOperationError(KindInvalidArguments, "arguments: %v", err)
	}
	return nil
}

// loadedConfiguration returns the configuration of the last successful
// configuration.load, or an error when a configuration has not been loaded
// yet.
func (server *Server) loadedConfiguration() (*config.Configuration, *operationError) {
	server.configurationMutex.RLock()
	defer server.configurationMutex.RUnlock()
	if server.configuration == nil {
		return nil, newOperationError(KindConfigurationNotLoaded,
			"the worker has not loaded a configuration yet (send configuration.load first)")
	}
	return server.configuration, nil
}

// replaceConfiguration sets the configuration for later operations.
func (server *Server) replaceConfiguration(configuration *config.Configuration) {
	server.configurationMutex.Lock()
	defer server.configurationMutex.Unlock()
	server.configuration = configuration
}
