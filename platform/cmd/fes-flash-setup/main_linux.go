// fes-flash-setup prepares a DE25-Nano's boot flash for FES.
//
// The start script runs it before the normal software, on every start. It
// writes "go" to its status file as soon as the normal software may start,
// which takes a few reads on every board that works. It writes "hold" for a
// board that may have the factory flash or an unfinished change, that has unknown
// contents which start the FPGA first, or whose user asked on the card to replace
// unknown contents: then it opens the setup page, shows the light, checks the
// whole flash, and stays if the board does need the setup. It never restarts the
// board.
package main

import (
	"compress/gzip"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/internal/flashsetup"
)

type options struct{ device, data, card, light, listen, name, status, manager string }

func main() {
	var o options
	flag.StringVar(&o.device, "device", "/dev/fes-flash-setup", "flash driver")
	flag.StringVar(&o.data, "data", "/usr/share/fes-flash-setup", "directory with manifest.json and flash.bin.gz")
	flag.StringVar(&o.card, "card", "/media/fat", "the card's FAT partition")
	flag.StringVar(&o.light, "light", "/sys/class/leds/hps_led0", "light to blink")
	flag.StringVar(&o.listen, "listen", ":80", "address of the setup page")
	flag.StringVar(&o.name, "name", "fes-setup.local", "name of the setup page")
	flag.StringVar(&o.status, "status", "/run/fes-flash-setup.status", "file that tells the start script to hold or go on")
	flag.StringVar(&o.manager, "manager", "/proc/device-tree/firmware/svc/fpga-mgr/status", "status of the FPGA manager in the device tree")
	flag.Parse()
	if err := run(o); err != nil {
		log.Fatal(err)
	}
}

// load reads the manifest and the new contents.
func load(directory string) (*flashsetup.Setup, error) {
	manifest, err := os.Open(filepath.Join(directory, "manifest.json"))
	if err != nil {
		return nil, err
	}
	defer manifest.Close()
	file, err := os.Open(filepath.Join(directory, "flash.bin.gz"))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	unpacked, err := gzip.NewReader(file)
	if err != nil {
		return nil, err
	}
	target, err := io.ReadAll(io.LimitReader(unpacked, 32<<20))
	if err != nil {
		return nil, err
	}
	return flashsetup.New(manifest, target)
}

func run(o options) error {
	setup, err := load(o.data)
	if err != nil {
		return err
	}
	flash, err := flashsetup.OpenDevice(o.device)
	if err != nil {
		return err
	}
	defer flash.Close()
	setup.Flash = flash
	setup.Safe = func() error {
		return flashsetup.NoWatchdog("/sys/class/watchdog", "", o.status+".debug")
	}
	setup.Backup = flashsetup.Card{Directory: filepath.Join(o.card, "fes")}
	request := filepath.Join(o.card, "FLASH-SETUP.TXT")

	pending := flashsetup.Pending(request)
	setup.Resume = pending
	begin := time.Now()
	state, err := setup.Look()
	log.Printf("quick look in %v: %s%s", time.Since(begin).Round(time.Millisecond), state, detail(err))
	if err != nil {
		return err
	}
	// Unknown contents that start the processor first may well work, so they
	// hold nothing up, unless the user asked for it. That counts whatever the
	// quick look says: it can miss a difference.
	asked, err := flashsetup.ReadRequest(request)
	if err != nil {
		log.Printf("%s: %v", request, err)
	}
	replace := asked.Replace
	if state == flashsetup.Unknown || state == flashsetup.Unsure {
		if err := flashsetup.Offer(request); err != nil {
			log.Printf("%s: %v", request, err)
		}
		replace = replace || setup.FPGAFirst()
	}
	if state != flashsetup.Unsure && !pending && !replace {
		return leave(o, setup, flash, state, nil)
	}

	// Without this file the start would go on during the change.
	if err := os.WriteFile(o.status, []byte("hold\n"), 0o644); err != nil {
		return err
	}
	page := flashsetup.NewPage(o.name)
	setup.Progress = func(step string, done, total int) {
		view := page.Now()
		view.Step, view.Percent = step, done*100/total
		page.Show(view)
	}
	stop := make(chan struct{})
	defer close(stop)
	go flashsetup.Blink(o.light, page, stop)
	// The check takes over a minute. Until it ends, the page says so and has no button.
	open := serve(o.listen, o.name, page)

	state, err = setup.Check()
	log.Printf("flash: %s%s", state, detail(err))
	if state != flashsetup.Factory && state != flashsetup.Interrupted && !(state == flashsetup.Unknown && err == nil && replace) {
		if pending || replace {
			report(request, state, err) // also sets the user's answer back to no
		}
		return leave(o, setup, flash, state, open)
	}
	show(page, state, err)

	// The user allowed an unfinished change before, and finishing it is safer
	// than leaving it.
	approved := state == flashsetup.Interrupted
	if !approved {
		asked, err := flashsetup.TakeRequest(request)
		if err != nil {
			log.Printf("%s: %v", request, err)
		}
		approved = state == flashsetup.Factory && asked.Install || state == flashsetup.Unknown && asked.Replace
		if !approved && asked != (flashsetup.Request{}) {
			report(request, state, errors.New("nothing was changed: the yes was for other contents"))
		}
	}
	// The button says what it does. From here on a yes to replacing unknown
	// contents holds for trying again too.
	replace = state == flashsetup.Unknown
	for {
		if approved {
			page.Show(flashsetup.View{State: state, Working: true, Step: "Starting"})
		} else {
			<-page.Started()
		}
		approved = false
		log.Print("starting the change")
		if err := flashsetup.Begin(request); err != nil {
			log.Printf("%s: %v", request, err)
		}
		state, err = setup.Install(replace)
		log.Printf("flash: %s%s", state, detail(err))
		report(request, state, err)
		show(page, state, err)
	}
}

// leave lets the normal software start. If the FPGA started first, that software
// can't work, so the page stays to say why. Otherwise a page that is open closes
// first, so that nothing of the setup runs beside that software.
func leave(o options, setup *flashsetup.Setup, flash *flashsetup.Device, state flashsetup.State, open *site) error {
	explain := ""
	switch {
	case state == flashsetup.Unknown && setup.FPGAFirst():
		explain = "the flash starts the FPGA first and could not be read twice the same: only the page can help"
	case state == flashsetup.Installed && flashsetup.StartedFPGAFirst(o.manager):
		explain = "the flash is ready, but the power has to be switched off and on"
	}
	// The normal software uses the same processor for the FPGA.
	if err := flash.Close(); err != nil {
		log.Print(err)
	}
	if explain == "" && open != nil {
		open.close()
	}
	if err := os.WriteFile(o.status, []byte("go\n"), 0o644); err != nil {
		return err
	}
	if explain == "" {
		return nil
	}
	log.Print(explain)
	if open != nil {
		open.page.Show(flashsetup.View{State: state})
	} else {
		page := flashsetup.NewPage(o.name)
		page.Show(flashsetup.View{State: state})
		serve(o.listen, o.name, page)
	}
	select {}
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
	case flashsetup.Factory, flashsetup.Interrupted, flashsetup.Restored, flashsetup.Broken, flashsetup.Unknown:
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

// site is the open setup page with its name on the network.
type site struct {
	page   *flashsetup.Page
	server *http.Server
	stop   chan struct{}
	ended  sync.WaitGroup
}

// serve opens the page and keeps trying: the network can come up long after
// this program.
func serve(listen, name string, page *flashsetup.Page) *site {
	s := &site{page: page, stop: make(chan struct{})}
	s.server = &http.Server{Addr: listen, Handler: page, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, MaxHeaderBytes: 16 << 10}
	s.ended.Go(func() { flashsetup.ServeName(s.stop, name, ownAddress, log.Printf) })
	s.ended.Go(func() {
		for {
			err := s.server.ListenAndServe()
			if errors.Is(err, http.ErrServerClosed) {
				return
			}
			log.Printf("setup page: %v", err)
			select {
			case <-s.stop:
				return
			case <-time.After(5 * time.Second):
			}
		}
	})
	return s
}

// close withdraws the name, frees the port and returns when both are done.
func (s *site) close() {
	close(s.stop)
	if err := s.server.Close(); err != nil {
		log.Printf("setup page: %v", err)
	}
	s.ended.Wait()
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
