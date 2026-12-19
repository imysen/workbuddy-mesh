package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/term"
	"workbuddymesh/internal/center"
)

func initAdmin() error {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return errors.New("请使用交互终端初始化管理员")
	}
	fmt.Print("设置管理员密码（12–72 字节）: ")
	password, err := term.ReadPassword(fd)
	fmt.Println()
	if err != nil {
		return err
	}
	defer clear(password)
	fmt.Print("确认管理员密码: ")
	confirm, err := term.ReadPassword(fd)
	fmt.Println()
	if err != nil {
		return err
	}
	defer clear(confirm)
	if !bytes.Equal(password, confirm) {
		return errors.New("密码不一致")
	}
	if err := center.InitAdmin(center.DataDir(), password); err != nil {
		return err
	}
	fmt.Println("管理员已初始化，请登录管理站。")
	return nil
}
func run() error {
	if len(os.Args) == 3 && os.Args[1] == "admin" && os.Args[2] == "init" {
		return initAdmin()
	}
	if len(os.Args) > 1 {
		return errors.New("用法: mesh-center [admin init]")
	}
	cfg, err := center.FromEnv()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return center.Run(ctx, cfg)
}
func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
