# Go SDK

Use the [nvfleetint Go package](https://pkg.go.dev/github.com/NVIDIA/fleet-intelligence-client/nvfleetint)
to access the Fleet Intelligence API. The package reference documents its methods and types.

## Install

```bash
go get github.com/NVIDIA/fleet-intelligence-client/nvfleetint
```

## Create a client

Set `NVFLEETINT_API_KEY` to your NGC API key. This example creates a client and prints the total number of nodes in your fleet.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/NVIDIA/fleet-intelligence-client/nvfleetint"
)

func main() {
	client, err := nvfleetint.NewClient(
		"https://api.fleet-intelligence.nvidia.com",
		os.Getenv("NVFLEETINT_API_KEY"),
	)
	if err != nil {
		log.Fatal(err)
	}

	page, err := client.ListNodes(context.Background(), nvfleetint.ListNodesOptions{})
	if err != nil {
		log.Fatal(err)
	}

	for _, node := range page.Nodes {
		fmt.Printf("%s\t%s\n", node.UUID, node.Hostname)
	}
	fmt.Println(page.Total)
}
```
