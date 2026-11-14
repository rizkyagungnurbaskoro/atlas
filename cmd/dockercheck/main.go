package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/moby/moby/client"
	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

func main() {
	cli, err := atlasdocker.NewClient()
	if err != nil {
		log.Fatalf("failed to create Docker client: %v", err)
	}
	defer cli.Close()

	ctx, cancel := context.WithTimeout(
		context.Background(),
		10*time.Second,
	)
	defer cancel()

	result, err := cli.ContainerList(ctx, client.ContainerListOptions{
		All: true,
	})
	if err != nil {
		log.Fatalf("failed to list containers: %v", err)
	}

	fmt.Println("Atlas connected to Docker Engine!")
	fmt.Printf("Found %d containers\n", len(result.Items))

	for _, container := range result.Items {
		fmt.Printf(
			"Container ID: %s, Image: %s, Status: %s\n",
			container.ID,
			container.Image,
			container.Status,
		)
	}
}
