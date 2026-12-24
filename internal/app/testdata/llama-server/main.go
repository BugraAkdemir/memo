// A stand-in for llama-server: it takes the same flags and answers the same
// addresses, without a model. What it does depends on the model file's name:
//
//	*damaged*  prints llama.cpp's complaint about a cut-off file and exits
//	*slow*     is not ready until <model>.ready exists
//	anything else is ready at once
//
// It writes its starts to <model>.starts and the questions it is asked to
// <model>.requests, one a line.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	port, model := "", ""
	for i, arg := range os.Args {
		if i+1 < len(os.Args) {
			switch arg {
			case "--port":
				port = os.Args[i+1]
			case "--model":
				model = os.Args[i+1]
			}
		}
	}
	if _, err := os.Stat(model); err != nil {
		// Memo also runs the engine with a model that does not exist, to learn
		// which flags it accepts.
		fmt.Fprintln(os.Stderr, "error loading model: failed to load model", model)
		os.Exit(1)
	}
	name := filepath.Base(model)
	if strings.Contains(name, "damaged") {
		fmt.Fprintln(os.Stderr, "llama_model_load: error loading model: tensor 'output.weight' data is not within the file bounds, model is corrupted or incomplete")
		os.Exit(1)
	}
	if f, err := os.OpenFile(model+".starts", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintln(f, strings.Join(os.Args[1:], " "))
		f.Close()
	}

	http.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(name, "slow") {
			if _, err := os.Stat(model + ".ready"); err != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		fmt.Fprint(w, `{"data":[{"id":"local-test"}]}`)
	})
	http.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Stream bool `json:"stream"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &req)
		if f, err := os.OpenFile(model+".requests", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			_, _ = f.Write(append(raw, '\n'))
			f.Close()
		}
		text, _ := json.Marshal("answer from " + name)
		if !req.Stream {
			fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%s},"finish_reason":"stop"}]}`, text)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s}}]}\n\n", text)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	})
	http.HandleFunc("/crash", func(w http.ResponseWriter, r *http.Request) { os.Exit(2) })
	if err := http.ListenAndServe("127.0.0.1:"+port, nil); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
