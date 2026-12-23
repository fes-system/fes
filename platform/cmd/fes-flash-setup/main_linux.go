// fes-flash-setup prepares a new DE25-Nano's boot flash for FES.
//
// It exits with 0 at once if the flash already holds the FES contents, so the
// normal software can start. Otherwise it does not return: it shows the setup
// page and the light, and waits for the user. It never restarts the board.
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/fes-system/fes/platform/internal/flashsetup"
)

func main() {
	device := flag.String("device", "/dev/fes-flash-setup", "flash driver")
	data := flag.String("data", "/usr/share/fes-flash-setup", "directory with manifest.json and flash.bin")
	card := flag.String("card", "/media/fat", "the card's FAT partition")
	light := flag.String("light", "/sys/class/leds/hps_led0", "light to blink")
	listen := flag.String("listen", ":80", "address of the setup page")
	name := flag.String("name", "fes-setup.local", "name of the setup page")
	flag.Parse()
	if err := run(*device, *data, *card, *light, *listen, *name); err != nil {
		log.Fatal(err)
	}
}

func run(device, data, card, light, listen, name string) error {
	manifest, err := os.Open(filepath.Join(data, "manifest.json"))
	if err != nil {
		return err
	}
	defer manifest.Close()
	target, err := os.ReadFile(filepath.Join(data, "flash.bin"))
	if err != nil {
		return err
	}
	setup, err := flashsetup.New(manifest, target)
	if err != nil {
		return err
	}
	flash, err := flashsetup.OpenDevice(device)
	if err != nil {
		return err
	}
	defer flash.Close()
	setup.Flash = flash
	setup.Backup = flashsetup.Card{Path: filepath.Join(card, "fes", "factory-flash.bin")}

	page := flashsetup.NewPage(name)
	setup.Progress = func(step string, done, total int) {
		view := page.Now()
		view.Step, view.Percent = step, done*100/total
		page.Show(view)
	}
	stop := make(chan struct{})
	defer close(stop)
	go flashsetup.Blink(light, page, stop)

	state, err := setup.Check()
	log.Printf("flash: %s%s", state, detail(err))
	if state == flashsetup.Installed {
		return nil
	}
	go serve(listen, name, page)

	request := filepath.Join(card, "FLASH-SETUP.TXT")
	show(page, state, err)
	approved := false
	if canInstall(state) {
		if approved, err = flashsetup.TakeRequest(request); err != nil {
			log.Printf("%s: %v", request, err)
		}
	} else {
		report(request, state, err)
	}
	for {
		if approved {
			page.Show(flashsetup.View{State: state, Working: true, Step: "Starting"})
		} else {
			<-page.Started()
		}
		approved = false
		log.Print("the user allowed the change")
		state, err = setup.Install()
		log.Printf("flash: %s%s", state, detail(err))
		report(request, state, err)
		show(page, state, err)
	}
}

// report leaves the result on the card, for a user without a network.
func report(path string, state flashsetup.State, err error) {
	if writeErr := flashsetup.WriteResult(path, string(state)+detail(err)); writeErr != nil {
		log.Printf("%s: %v", path, writeErr)
	}
}

func detail(err error) string {
	if err == nil {
		return ""
	}
	return fmt.Sprintf(" (%v)", err)
}

func canInstall(state flashsetup.State) bool {
	switch state {
	case flashsetup.Factory, flashsetup.Interrupted, flashsetup.Restored, flashsetup.Broken:
		return true
	}
	return false
}

func show(page *flashsetup.Page, state flashsetup.State, err error) {
	view := flashsetup.View{State: state, CanInstall: canInstall(state)}
	if err != nil {
		view.Problem = err.Error()
	}
	page.Show(view)
}

// serve keeps trying: the network can come up long after this program.
func serve(listen, name string, page http.Handler) {
	go func() {
		for {
			conn, err := net.ListenMulticastUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353})
			if err == nil {
				err = flashsetup.AnswerName(conn, name, ownAddress)
				conn.Close()
			}
			log.Printf("name service: %v", err)
			time.Sleep(5 * time.Second)
		}
	}()
	server := &http.Server{Addr: listen, Handler: page, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, MaxHeaderBytes: 16 << 10}
	for {
		if err := server.ListenAndServe(); errors.Is(err, http.ErrServerClosed) {
			return
		} else {
			log.Printf("setup page: %v", err)
		}
		time.Sleep(5 * time.Second)
	}
}

// ownAddress is this board's address on the way to another one.
func ownAddress(to net.IP) net.IP {
	conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: to, Port: 9})
	if err != nil {
		return nil
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).IP
}
