// Package main 启动仅监听私网的 WorkBuddy Mesh 节点控制服务。
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"workbuddymesh/internal/worker"
)

var version = "dev"

func main() {
	path := flag.String("config", "/etc/mesh-worker/worker.json", "节点配置文件")
	check := flag.Bool("check-config", false, "仅校验配置，不创建身份、不联网")
	compare := flag.String("compare-config", "", "与另一份配置逐项对比，仅限 --check-config")
	showVersion := flag.Bool("version", false, "显示版本")
	checkReady := flag.Bool("check-ready", false, "容器内检查本机服务就绪状态")
	flag.Parse()
	if *checkReady {
		if err := worker.CheckReady(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *showVersion {
		fmt.Println(version)
		return
	}
	if flag.NArg() != 0 {
		log.Fatal("不接受额外参数")
	}
	if *compare != "" && !*check {
		log.Fatal("--compare-config 必须与 --check-config 一起使用")
	}
	cfg, err := worker.LoadConfig(*path)
	if err != nil {
		log.Fatal(err)
	}
	if *check {
		if *compare != "" {
			other, err := worker.LoadConfig(*compare)
			if err != nil {
				log.Fatal(err)
			}
			if cfg != other {
				log.Fatal("传入配置与现有配置不一致，请核对节点 ID、监听地址、中控地址、证书指纹和状态目录")
			}
		}
		fmt.Printf("配置有效 nodeId=%s listen=%s stateDir=%s\n", cfg.NodeID, cfg.Listen, cfg.StateDir)
		return
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := worker.Run(ctx, cfg, version); err != nil {
		log.Fatal(err)
	}
}
