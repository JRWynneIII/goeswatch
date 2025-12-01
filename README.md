# GOESWatch

This is a WIP project that aims to replicate the functionality of [`goesrecv`/`goeslrit`/`goesproc`](https://github.com/pietern/goestools). 

At the time of writing, the whole LRIT stack is in a *mostly* working state. Image processing is not implemented yet, but LRIT files are decoded/demuxed from the byte stream, and ABI images (in LRIT format), NWS images (in LRIT format), and EMWIN text are all working correctly. There is currently a small bug in the RICE decompression process that create appropriately sized LRIT files for ABI images, but the resulting images are not clean. 

Please do not use this.

If you feel you must, I recommend using [`xrit2img`](http://www.alblas.demon.nl/wsat/software/soft_msg.html) to convert the LRIT files to images.

But seriously, this is not done yet and is broken. Don't use it. Don't look at the code; its gross. Here be dragons.

### Acknowledgements

As with all my other LRIT/SDR projects, I'd like to MASSIVELY thank the [`goestools`](https://github.com/pietern/goestools) project (Copyright (c) 2017, Pieter Noordhuis), and the [Open Satellite Project's `SatHelperApp` and `libsathelper`](https://github.com/opensatelliteproject/SatHelperApp) (Copyright (c) 2018 Open Satellite Project). All of your projects have been amazing resources. I owe you all a coffee :)
