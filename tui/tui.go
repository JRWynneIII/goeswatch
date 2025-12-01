package tui

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/log"
	"github.com/gdamore/tcell/v2"
	"github.com/jrwynneiii/ccsds_tools"
	"github.com/jrwynneiii/ccsds_tools/layers/datalink"
	"github.com/jrwynneiii/ccsds_tools/layers/physical"
	"github.com/jrwynneiii/ccsds_tools/layers/session"
	"github.com/jrwynneiii/ccsds_tools/lrit"
	"github.com/jrwynneiii/ccsds_tools/pipeline"
	"github.com/jrwynneiii/goestuner/radio"
	"github.com/jrwynneiii/goestuner/types"
	"github.com/navidys/tvxwidgets"
	"github.com/rivo/tview"
)

// Making this global so that all modules can set the log output to this io.Writer
var LogOut *tview.TextView

func StartUI(pipeline *pipeline.Pipeline, decoder *datalink.Decoder, demodulator *physical.Demodulator, r *radio.SDR, outputDir string, sdrEnabled bool, enableFFT bool, tuiConf types.Tui) {
	app := tview.NewApplication()

	LogOut = tview.NewTextView().
		SetDynamicColors(true).
		SetRegions(true).
		SetWordWrap(true)

	var logMutex sync.Mutex
	LogOut.SetChangedFunc(func() {
		logMutex.Lock()
		LogOut.ScrollToEnd()
		app.Draw()
		logMutex.Unlock()
	})

	LogOut.SetBorder(true).SetTitle("Log Output")
	log.SetOutput(LogOut)

	// Init our tables
	lockData := &LockTableData{}
	//channelStats := tview.NewTable().SetContent(channelData)
	lockTable := tview.NewTable().SetContent(lockData)
	//channelStats.SetSelectable(false, false).SetBorder(true).SetTitle("Per-Channel Stats")
	lockTable.SetSelectable(false, false).SetBorder(false)

	// Init the FFT plot
	signalPlot := tvxwidgets.NewPlot()
	signalPlot.SetLineColor([]tcell.Color{tcell.ColorLightSkyBlue})
	signalPlot.SetMarker(tvxwidgets.PlotMarkerBraille)
	signalPlot.SetBorder(true)
	signalPlot.SetTitle("Signal")

	lritData := &LRITTableData{}
	lritTable := tview.NewTable().SetContent(lritData)
	lritTable.SetSelectable(true, true).SetBorder(false)

	lritBox := tview.NewFlex()
	lritBox.SetDirection(tview.FlexRow)
	lritBox.AddItem(lritTable, 0, 1, false)
	lritBox.SetTitle("LRIT Files Rx'd")
	lritBox.SetBorder(true)
	//lritBox.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
	//	switch event.Key() {
	//	case tcell.KeyDown:
	//	case tcell.KeyUp:
	//	case tcell.KeyEnter:
	//	}
	//})

	decoderStats := tview.NewFlex().SetDirection(tview.FlexRow)
	decoderStats.AddItem(lockTable, 0, 6, false)
	decoderStats.SetBorder(true)
	decoderStats.SetTitle("Decoder Status")

	// Init our page and columns
	page := tview.NewFlex().SetDirection(tview.FlexColumn)

	leftCol := tview.NewFlex().SetDirection(tview.FlexRow)
	leftCol.AddItem(lritBox, 0, 6, false)
	leftCol.AddItem(decoderStats, 0, 1, false)
	if enableFFT {
		leftCol.AddItem(signalPlot, 0, 2, false)
	}

	lritDescBox := tview.NewTextView().
		SetDynamicColors(true).
		SetRegions(true).
		SetWordWrap(true).
		SetScrollable(true)

	lritDescBox.SetChangedFunc(func() {
		app.Draw()
	})

	lritDescBox.SetBorder(true)
	lritDescBox.SetTitle("LRIT File Contents")

	rightCol := tview.NewFlex().SetDirection(tview.FlexRow)
	rightCol.AddItem(lritDescBox, 0, 4, true)
	if tuiConf.EnableLogOutput {
		rightCol.AddItem(LogOut, 0, 2, false)
	}
	page.AddItem(leftCol, 0, 2, false)
	page.AddItem(rightCol, 0, 5, false)

	sessionOut := pipeline.Layers[ccsds_tools.SessionLayer].(*session.LRITGen).GetOutput().(*chan *lrit.File)
	//descHasFocus := false

	app.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		switch event.Key() {
		case tcell.KeyTab:
			if lritTable.HasFocus() {
				app.SetFocus(lritDescBox)
			} else if lritDescBox.HasFocus() {
				app.SetFocus(LogOut)
			} else {
				app.SetFocus(lritTable)
			}
		case tcell.KeyEnter:
			selectedRow, _ := lritTable.GetSelection()
			lf := LRITTableList.Files[selectedRow]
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
Version: %d, VCDU Version: %d
Primary Header:
	Type: %d
	Length: %d bytes
	File Type: %q
	All Header Length: %d bytes
	Data zone Length: %d bytes
	Actual length of data zone: %d bytes
Secondary Headers:
	%s
Data: `
			var secondaryHeaderStr string
			for shname, sh := range secondaryHeaderList {
				secondaryHeaderStr = fmt.Sprintf("%s\n\t%s:%s", secondaryHeaderStr, shname, sh)
			}

			output := fmt.Sprintf(msg, lf.VCID, lf.Version, lf.VCDUVersion, lf.PrimaryHeader.Type, lf.PrimaryHeader.Length, ftype, lf.PrimaryHeader.AllHeaderLength, lf.PrimaryHeader.DataLength/8, len(lf.Data), secondaryHeaderStr)
			dataOutput := string(lf.Data)
			if lf.ContainsZipArchive() {
				dataOutput = ""
				for name, contents := range lf.UnzippedData {
					dataOutput = fmt.Sprintf("%s%s:\n%s", dataOutput, name, string(contents))
				}
			}

			output = strings.Join([]string{output, dataOutput}, "\n")
			lritDescBox.Clear()
			fmt.Fprint(lritDescBox, output)
		}
		switch event.Rune() {
		case 'q':
			app.Stop()
		case 'f':
			//Pause radio
			if sdrEnabled {
				app.Suspend(func() {
					// Reset to stdout log output and Pause the radio
					log.SetOutput(os.Stdout)
					log.Debugf("Pausing SDR")
					r.Pause()
					//Wait for physical layer to drain
					log.Debug("Flushing pipeline")
					pipeline.Flush()

					//Reset stats
					log.Debug("Resetting channel and decoder stats")
					ResetChannelAndDecoderStats()

					//Reset datalink layer
					log.Debug("Resetting pipeline and guage stats")
					pipeline.Reset()

					//Restart radio
					log.Debug("Reconnecting to SDR...")
					r.Connect()
					log.Debug("Flushed!")
					log.SetOutput(LogOut)
				})
			}
		}
		return event
	})
	//Update all data in our UI.
	go func() {
		for {
			// Gather stats from decoder
			decoder.StatsMutex.RLock()
			frameLock := decoder.FrameLock
			totalFrames := decoder.TotalFramesProcessed

			decoder.StatsMutex.RUnlock()

			//Update signal plot data and SNR
			demodulator.FFTMutex.RLock()
			fft := demodulator.CurrentFFT
			snr := demodulator.CurrentSNR
			snravg := demodulator.AvgSNR
			snrpeak := demodulator.PeakSNR
			demodulator.FFTMutex.RUnlock()

			//Update decoder stats
			WriteOverallDecoderStats(DecoderStats{
				FrameLock:    frameLock,
				TotalPackets: totalFrames,
				SNR:          snr,
				AvgSNR:       snravg,
				PeakSNR:      snrpeak,
			})

			if len(fft) > 0 {
				var bins []float64
				for _, val := range fft {
					bins = append(bins, val)
				}
				signalPlot.SetData([][]float64{bins})
			}

			app.Draw()
			//Sleep half a second
			time.Sleep(time.Duration(tuiConf.RefreshMs) * time.Millisecond)

		}
	}()

	go func() {
		for {
			select {
			case f := <-*sessionOut:
				LRITTableList.Files = append(LRITTableList.Files, f)
				log.Infof("Got file %s from session layer", f.GetName())
				if len(outputDir) > 0 {
					f.WriteFile(outputDir)
				}
			}
		}
	}()

	// Start the TUI
	if err := app.SetRoot(page, true).EnableMouse(false).SetFocus(lritTable).Run(); err != nil {
		log.Fatalf("Could not start UI: %v", err)
	}
}
