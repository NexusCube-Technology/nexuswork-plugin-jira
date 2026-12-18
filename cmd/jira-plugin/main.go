package main

import (
	"log"

	sdk "github.com/NexusCube-Technology/nexuswork-plugin-sdk-go"

	"github.com/NexusCube-Technology/nexuswork-plugin-jira/internal/jira"
)

func main() {
	srv := sdk.NewServer(jira.Manifest())
	jira.RegisterHandlers(srv)

	log.Printf("nexuswork-plugin-jira %s listening...", jira.PluginVersion)
	if err := srv.ListenAndServe(""); err != nil {
		log.Fatalf("jira plugin server exited: %v", err)
	}
}
