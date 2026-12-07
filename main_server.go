//go:build !desktop

package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "routing" {
		os.Exit(routingMain(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "decisions-eval" {
		os.Exit(decisionsEvalMain(os.Args[2:]))
	}
	o := defineServerFlags()
	flag.Parse()
	if o.freezeRegister != "" {
		msg, err := registerFrozen(o.cfg.FrozenState, o.freezeRegister, time.Now())
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(msg)
		return
	}
	if o.sttFetch {
		if err := o.fetchSTT(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := o.finish(); err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	d, err := newDashServer(ctx, o, nil)
	if err != nil {
		log.Fatal(err)
	}
	l, err := net.Listen("tcp", o.addr)
	if err != nil {
		log.Fatal(err)
	}
	if err := d.serve(ctx, l); err != nil {
		log.Fatal(err)
	}
}
