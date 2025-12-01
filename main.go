package main

import (
	"errors"
	"fmt"
	"os"
	"runtime/pprof"
	"strings"
	"time"

	"github.com/alecthomas/kong"
	"github.com/charmbracelet/log"
	"github.com/jrwynneiii/ccsds_tools"
	"github.com/jrwynneiii/ccsds_tools/layers/datalink"
	"github.com/jrwynneiii/ccsds_tools/layers/physical"
	"github.com/jrwynneiii/ccsds_tools/layers/session"
	"github.com/jrwynneiii/ccsds_tools/lrit"
	"github.com/jrwynneiii/ccsds_tools/pipeline"
	"github.com/jrwynneiii/goestuner/config"
	"github.com/jrwynneiii/goestuner/radio"
	"github.com/jrwynneiii/goestuner/types"
	"github.com/jrwynneiii/goeswatch/tui"
	"github.com/jrwynneiii/goeswatch/ziq"

	"github.com/knadh/koanf/parsers/hcl"
	"github.com/knadh/koanf/providers/env/v2"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"
)

var cli struct {
	Conf    string `help:"Set path to a config file (Default: [./config.hcl, ~/.config/goeswatch/config.hcl, /etc/goeswatch/config.hcl])"`
	Verbose bool   `help:"Prints debug output by default"`
	Profile bool   `help:"Output a pprof profile"`
	Probe   struct {
	} `cmd:"" help:"List the available radios and SoapySDR configuration"`
	Daemon struct {
		File      string `help:"Path to a ziq IQ file"`
		OutputDir string `help:"Directory to output LRIT files"`
		NoTui     bool   `help:"Disables the tui and just outputs text"`
	} `cmd:"" help:"Starts the TUI and connects to the SDR"`
	Config struct {
	} `cmd:"" help:"Opens the configuration file creator"`
}

var configFile = koanf.New(".")

func getConfigPath() string {
	if len(cli.Conf) > 0 {
		log.Infof("Using config file: %s", cli.Conf)
		return cli.Conf
	}

	paths := []string{"./config.hcl", "~/.config/goeswatch/config.hcl", "/etc/goeswatch/config.hcl"}
	for _, path := range paths {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			log.Infof("Found config file: %s", path)
			return path
		}
	}
	log.Info("Config file not found!")
	return ""
}

func main() {
	log.Info("Starting GOESWatcher")
	flags := kong.Parse(&cli)
	if cli.Verbose {
		log.SetLevel(log.DebugLevel)
	}
	log.SetReportCaller(true)

	if cli.Profile {
		prof, err := os.Create("./cpu.pprof")
		if err != nil {
			panic(err)
		}
		pprof.StartCPUProfile(prof)
		defer pprof.StopCPUProfile()
	}

	if err := configFile.Load(file.Provider(getConfigPath()), hcl.Parser(true)); err != nil {
		log.Errorf("Could not read config file: %v", err)
		log.Errorf("If you haven't run goeswatch before, run `goeswatch config` to generate a config file!")
		log.Error("Attempting to use environment variables")
		configFile.Load(env.Provider("", env.Opt{
			Prefix: "GOESTUNER_",
			TransformFunc: func(k, v string) (string, any) {
				key := strings.ToLower(strings.TrimPrefix(k, "GOESTUNER_"))
				k = strings.Replace(key, "_", ".", 1)
				fmt.Printf("Found config env var: %s=%v\n", k, v)
				return k, v
			},
		}), nil)

	}

	switch flags.Command() {
	case "config":
		config.AutoConfig(getConfigPath())
	case "probe":
		if s, err := radio.InitSoapySDR(); err == nil {
			s.LogAllSoapySDRDevices()
		} else {
			panic(err)
		}
	case "daemon":
		xritChunkSize := uint(configFile.Int("xrit.chunk_size"))
		log.Debugf("Starting CCSDS pipeline")

		pipeline := pipeline.New(configFile)
		pipeline.Register(ccsds_tools.PhysicalLayer)
		pipeline.Register(ccsds_tools.DataLinkLayer)
		pipeline.Register(ccsds_tools.TransportLayer)
		pipeline.Register(ccsds_tools.SessionLayer)

		sessionOut := pipeline.Layers[ccsds_tools.SessionLayer].(*session.LRITGen).GetOutput().(*chan *lrit.File)
		samplesIn := pipeline.Layers[ccsds_tools.PhysicalLayer].GetInput().(*chan []complex64)
		demod := pipeline.Layers[ccsds_tools.PhysicalLayer].(*physical.Demodulator)
		decode := pipeline.Layers[ccsds_tools.DataLinkLayer].(*datalink.Decoder)
		sdrEnabled := true
		enableFFT := true
		var r *radio.SDR

		if len(cli.Daemon.File) == 0 {
			rdef := types.Radio{
				Driver:      configFile.String("radio.driver"),
				Name:        configFile.String("radio.name"),
				DeviceIndex: configFile.String("radio.device_index"),
				Address:     configFile.String("radio.address"),
				Gain:        configFile.Int("radio.gain"),
				Frequency:   configFile.Float64("radio.frequency"),
				SampleRate:  configFile.Float64("radio.sample_rate"),
				Decimation:  configFile.Int("radio.decimation"),
			}

			log.Debugf("Found radio definition for %s (%s): %##v", rdef.Name, rdef.DeviceIndex, rdef)
			r = radio.New(rdef, xritChunkSize, samplesIn)
			r.Connect()
			go r.Start()
			log.Debug("Starting init of SDR")
			defer r.Destroy()
		} else {
			sdrEnabled = false
			enableFFT = false
			output := ziq.Load(cli.Daemon.File)
			log.Infof("ZIQ Header: %##v", output.Header)
			go func() {
				for !output.Done {
					chunk := output.GetNextChunk(int(xritChunkSize))
					*samplesIn <- chunk
				}
				log.Infof("Finished reading ZIQ file")
			}()
		}

		pipeline.Start()

		defer pipeline.Destroy()

		if cli.Daemon.NoTui {
			log.Info("Launching consumer...")
			go func() {
				for {
					select {
					case lf := <-*sessionOut:
						log.Infof("Got LRIT file (Version: %d, VCDUVersion: %d) with primary header: %##v, and secondary headers: %##v", lf.Version, lf.VCDUVersion, lf.PrimaryHeader, lf.SecondaryHeaders)
						if lf.IsImageFile() {
							var ftype string
							switch lf.PrimaryHeader.FileType {
							case 0:
								ftype = "Image Data"
							case 1:
								ftype = "Service Message"
							case 2:
								ftype = "Alphanumeric Text"
							case 3:
								ftype = "Encryption Key Msg"
							case 128:
								ftype = "Meteorological Data"
							default:
								ftype = fmt.Sprintf("%d", lf.PrimaryHeader.FileType)
							}

							secondaryHeaderList := make(map[string]string)
							for _, sh := range lf.SecondaryHeaders {
								switch sh.(type) {
								case lrit.ImageStructureHeader:
									msg := `
			Type: %d
			Length: %d
			BitsPerPixel: %d
			Number of Columns: %d
			Number of Rows: %d
			Compression Flag: %d`
									secondaryHeaderList["Image Structure Header"] = fmt.Sprintf(msg, sh.(lrit.ImageStructureHeader).Type, sh.(lrit.ImageStructureHeader).Length, sh.(lrit.ImageStructureHeader).BitsPerPixel, sh.(lrit.ImageStructureHeader).NumCols, sh.(lrit.ImageStructureHeader).NumRows, sh.(lrit.ImageStructureHeader).IsCompressed)

								case lrit.ImageNavigationHeader:
									//TODO: Replace the projection name with a string to represent it
									msg := `
			Type: %d
			Length: %d
			Projection Name: %q
			Column Scaling Factor: %d
			Line Scaling Factor: %d
			Column Offset: %d
			Line Offset: %d`
									secondaryHeaderList["Image Navigation Header"] = fmt.Sprintf(msg, sh.(lrit.ImageNavigationHeader).Type, sh.(lrit.ImageNavigationHeader).Length, sh.(lrit.ImageNavigationHeader).ProjectionName, sh.(lrit.ImageNavigationHeader).ColumnScalingFactor, sh.(lrit.ImageNavigationHeader).LineScalingFactor, sh.(lrit.ImageNavigationHeader).ColumnOffset, sh.(lrit.ImageNavigationHeader).LineOffset)
								case lrit.ImageDataFunctionHeader:
									msg := `
			Type: %d
			Length: %d
			Data Definition: %q`
									secondaryHeaderList["Image Data Function Header"] = fmt.Sprintf(msg, sh.(lrit.ImageDataFunctionHeader).Type, sh.(lrit.ImageDataFunctionHeader).Length, sh.(lrit.ImageDataFunctionHeader).DataDefinition)
								case lrit.AnnotationHeader:
									msg := `
			Type: %d
			Length: %d
			Text: %q`
									secondaryHeaderList["Annotation Header"] = fmt.Sprintf(msg, sh.(lrit.AnnotationHeader).Type, sh.(lrit.AnnotationHeader).Length, sh.(lrit.AnnotationHeader).Text)
								case lrit.TimestampHeader:
									msg := `
			Type: %d
			Length: %d
			Time: %d`
									secondaryHeaderList["Timestamp Header"] = fmt.Sprintf(msg, sh.(lrit.TimestampHeader).Type, sh.(lrit.TimestampHeader).Length, sh.(lrit.TimestampHeader).Time)
								case lrit.AncillaryTextHeader:
									msg := `
			Type: %d
			Length: %d
			Text: %q`
									secondaryHeaderList["Ancillary Text Header"] = fmt.Sprintf(msg, sh.(lrit.AncillaryTextHeader).Type, sh.(lrit.AncillaryTextHeader).Length, sh.(lrit.AncillaryTextHeader).Text)
								case lrit.KeyHeader:
									msg := `
			Type: %d
			Length: %d`
									secondaryHeaderList["Key Header"] = fmt.Sprintf(msg, sh.(lrit.KeyHeader).Type, sh.(lrit.KeyHeader).Length)
								case lrit.SegmentIdentificationHeader:
									msg := `
			Type: %d
			Length: %d
			ImageIdentifier: %d
			SequenceNumber: %d
			StartColumn: %d
			StartLine: %d    
			MaxSegment:  %d   
			MaxColumn: %d   
			MaxRow: %d`

									secondaryHeaderList["Segment Identification Header"] = fmt.Sprintf(msg, sh.(lrit.SegmentIdentificationHeader).Type, sh.(lrit.SegmentIdentificationHeader).Length, sh.(lrit.SegmentIdentificationHeader).ImageIdentifier, sh.(lrit.SegmentIdentificationHeader).SequenceNumber, sh.(lrit.SegmentIdentificationHeader).StartColumn, sh.(lrit.SegmentIdentificationHeader).StartLine, sh.(lrit.SegmentIdentificationHeader).MaxSegment, sh.(lrit.SegmentIdentificationHeader).MaxColumn, sh.(lrit.SegmentIdentificationHeader).MaxRow)
								case lrit.NOAASpecificHeader:
									// TODO: Turn Product ID and sub product id to strings
									msg := `
			Type: %d
			Length: %d
			Agency: %q
			ProductID: %d
			ProductSubID: %d
			Parameter: %d    
			NOAASpecificCompression: %d`

									secondaryHeaderList["NOAA Specific Header"] = fmt.Sprintf(msg, sh.(lrit.NOAASpecificHeader).Type, sh.(lrit.NOAASpecificHeader).Length, sh.(lrit.NOAASpecificHeader).Agency, sh.(lrit.NOAASpecificHeader).ProductID, sh.(lrit.NOAASpecificHeader).ProductSubID, sh.(lrit.NOAASpecificHeader).Parameter, sh.(lrit.NOAASpecificHeader).NOAASpecificCompression)
								case lrit.HeaderStructureRecordHeader:
									msg := "\n\tType: %d\n\tLength: %d\n\tStructure: %q"

									secondaryHeaderList["Header Structure Header"] = fmt.Sprintf(msg, sh.(lrit.HeaderStructureRecordHeader).Type, sh.(lrit.HeaderStructureRecordHeader).Length, sh.(lrit.HeaderStructureRecordHeader).Structure)
								case lrit.RiceCompressionHeader:
									msg := `
			Type: %d
			Length: %d
			Flags: %d
			PixelsPerBlock: %d
			ScanlinesPerPacket: %d`

									secondaryHeaderList["Rice Compression Header"] = fmt.Sprintf(msg, sh.(lrit.RiceCompressionHeader).Type, sh.(lrit.RiceCompressionHeader).Length, sh.(lrit.RiceCompressionHeader).Flags, sh.(lrit.RiceCompressionHeader).PixelsPerBlock, sh.(lrit.RiceCompressionHeader).ScanlinesPerPacket)
								}
							}

							msg := `VCID: %d
	Version:	 %d, VCDU Version: %d
	Primary 	Header:
			Type: %d
			Length: %d bytes
			File Type: %q
			All Header Length: %d bytes
			Data zone Length: %d bytes
			Actual length of data zone: %d bytes
	Secondar	y Headers:
			%s`
							var secondaryHeaderStr string
							for shname, sh := range secondaryHeaderList {
								secondaryHeaderStr = fmt.Sprintf("%s\n\t%s:%s", secondaryHeaderStr, shname, sh)
							}

							output := fmt.Sprintf(msg, lf.VCID, lf.Version, lf.VCDUVersion, lf.PrimaryHeader.Type, lf.PrimaryHeader.Length, ftype, lf.PrimaryHeader.AllHeaderLength, lf.PrimaryHeader.DataLength/8, len(lf.Data), secondaryHeaderStr)
							log.Info(output)
						}
						//f.WriteFile(cli.Daemon.OutputDir)
					default:
						time.Sleep(50 * time.Millisecond)
					}
				}
			}()
			for {
			}
		}

		go func() {
			for {
				log.Infof("Locked: %v\tCurrent SNR: %f\tDecoded Packets: %v\tDropped packets: %v", decode.FrameLock, demod.CurrentSNR, decode.RxPacketsPerChannel, decode.DroppedPacketsPerChannel)
				log.Infof("Buffers: samplesIn: %d, transportOut: %d", len(*samplesIn), len(*sessionOut))
				time.Sleep(5 * time.Second)
				if len(*samplesIn) == 0 {
					break
				}
			}
		}()

		tuiDef := types.Tui{
			RefreshMs:           configFile.Int("tui.refresh_ms"),
			RsThresholdWarnPct:  configFile.Float64("tui.rs_threshold_warn_pct"),
			RsThresholdCritPct:  configFile.Float64("tui.rs_threshold_crit_pct"),
			VitThresholdWarnPct: configFile.Float64("tui.vit_threshold_warn_pct"),
			VitThresholdCritPct: configFile.Float64("tui.vit_threshold_crit_pct"),
			EnableLogOutput:     configFile.Bool("tui.enable_log_output"),
		}

		tui.StartUI(pipeline, decode, demod, r, cli.Daemon.OutputDir, sdrEnabled, enableFFT, tuiDef)

	default:
		log.Info("Command not recognized")
	}
}
