.ONESHELL:
PRODUCT_NAME=libcore
BASENAME=$(PRODUCT_NAME)
BINDIR=bin
LIBNAME=$(PRODUCT_NAME)
CLINAME=HiddifyCli

BRANCH=$(shell git branch --show-current)
VERSION=$(shell git describe --tags || echo "unknown version")
ifeq ($(OS),Windows_NT)
Not available for Windows! use bash in WSL
endif

TAGS=with_gvisor,with_quic,with_wireguard,with_ech,with_utls,with_clash_api,with_grpc
IOS_ADD_TAGS=with_dhcp,with_low_memory,with_conntrack
GOBUILDLIB=CGO_ENABLED=1 go build -trimpath -tags $(TAGS) -ldflags="-w -s" -buildmode=c-shared
GOBUILDSRV=CGO_ENABLED=1 go build -ldflags "-s -w" -trimpath -tags $(TAGS)

.PHONY: protos
protos:
	protoc --go_out=./ --go-grpc_out=./ --proto_path=hiddifyrpc hiddifyrpc/*.proto
	protoc --js_out=import_style=commonjs,binary:./extension/html/rpc/ --grpc-web_out=import_style=commonjs,mode=grpcwebtext:./extension/html/rpc/ --proto_path=hiddifyrpc hiddifyrpc/*.proto
	npx browserify extension/html/rpc/extension.js >extension/html/rpc.js


lib_install:
	go install -v github.com/sagernet/gomobile/cmd/gomobile@v0.1.1
	go install -v github.com/sagernet/gomobile/cmd/gobind@v0.1.1
	npm install

headers:
	go build -buildmode=c-archive -o $(BINDIR)/$(LIBNAME).h ./custom

android: lib_install
	gomobile bind -v -androidapi=21 -javapkg=io.nekohasekai -libname=box -tags=$(TAGS) -trimpath -target=android -o $(BINDIR)/$(LIBNAME).aar github.com/sagernet/sing-box/experimental/libbox ./mobile

ios-full: lib_install
	gomobile bind -v  -target ios,iossimulator,tvos,tvossimulator,macos -libname=box -tags=$(TAGS),$(IOS_ADD_TAGS) -trimpath -ldflags="-w -s" -o $(BINDIR)/$(PRODUCT_NAME).xcframework github.com/sagernet/sing-box/experimental/libbox ./mobile 
	mv $(BINDIR)/$(PRODUCT_NAME).xcframework $(BINDIR)/$(LIBNAME).xcframework 
	cp Libcore.podspec $(BINDIR)/$(LIBNAME).xcframework/

ios: lib_install
	gomobile bind -v  -target ios -libname=box -tags=$(TAGS),$(IOS_ADD_TAGS) -trimpath -ldflags="-w -s" -o $(BINDIR)/Libcore.xcframework github.com/sagernet/sing-box/experimental/libbox ./mobile
	cp Info.plist $(BINDIR)/Libcore.xcframework/


webui:
	@if curl -fsSL --connect-timeout 10 --retry 2 -o webui.zip https://github.com/hiddify/Yacd-meta/archive/gh-pages.zip && unzip -d ./ -q webui.zip && [ -d Yacd-meta-gh-pages ]; then \
		rm -f webui.zip; \
		rm -rf $(BINDIR)/webui; \
		mv Yacd-meta-gh-pages $(BINDIR)/webui; \
	else \
		rm -f webui.zip; \
		echo "Warning: failed to download webui, keeping existing $(BINDIR)/webui"; \
		if [ ! -d $(BINDIR)/webui ] && [ -d wrt/files/webui ]; then cp -r wrt/files/webui $(BINDIR)/webui; fi; \
	fi

.PHONY: build
windows-core:
	env GOOS=windows GOARCH=amd64 CC=x86_64-w64-mingw32-gcc $(GOBUILDLIB) -o $(BINDIR)/$(LIBNAME).dll ./custom

windows-amd64:
	set -e
	curl http://localhost:18020/exit || echo "exited"
	env GOOS=windows GOARCH=amd64 CC=x86_64-w64-mingw32-gcc $(GOBUILDLIB) -o $(BINDIR)/$(LIBNAME).dll ./custom
	if [ ! -f $(BINDIR)/$(LIBNAME).dll ]; then echo "Error: $(LIBNAME).dll not built"; exit 1; fi
	go install -mod=readonly github.com/akavel/rsrc@latest ||echo "rsrc error in installation"
	go run ./cli tunnel exit
	cp $(BINDIR)/$(LIBNAME).dll ./$(LIBNAME).dll 
	$$(go env GOPATH)/bin/rsrc -ico ./assets/hiddify-cli.ico -o ./cli/bydll/cli.syso ||echo "rsrc error in syso"
	env GOOS=windows GOARCH=amd64 CC=x86_64-w64-mingw32-gcc CGO_LDFLAGS="$(LIBNAME).dll" $(GOBUILDSRV) -o $(BINDIR)/$(CLINAME).exe ./cli/bydll
	rm -f ./$(LIBNAME).dll
	if [ ! -f $(BINDIR)/$(CLINAME).exe ]; then echo "Error: $(CLINAME).exe not built"; exit 1; fi
	make webui
	

linux-amd64:
	mkdir -p $(BINDIR)/lib
	env GOOS=linux GOARCH=amd64 $(GOBUILDLIB) -o $(BINDIR)/lib/$(LIBNAME).so ./custom
	mkdir lib
	cp $(BINDIR)/lib/$(LIBNAME).so ./lib/$(LIBNAME).so
	env GOOS=linux GOARCH=amd64  CGO_LDFLAGS="./lib/$(LIBNAME).so" $(GOBUILDSRV) -o $(BINDIR)/$(CLINAME) ./cli/bydll
	rm -rf ./lib
	chmod +x $(BINDIR)/$(CLINAME)
	make webui


linux-custom:
	mkdir -p $(BINDIR)/
	#env GOARCH=mips $(GOBUILDSRV) -o $(BINDIR)/$(CLINAME) ./cli/
	go build -ldflags "-s -w" -trimpath -tags $(TAGS) -o $(BINDIR)/$(CLINAME) ./cli/
	chmod +x $(BINDIR)/$(CLINAME)
	make webui

macos-amd64:
	mkdir -p $(BINDIR)
	env GOOS=darwin GOARCH=amd64 CC="clang" CGO_CFLAGS="-target x86_64-apple-macos10.15" CGO_LDFLAGS="-target x86_64-apple-macos10.15" CGO_ENABLED=1 go build -trimpath -tags $(TAGS),$(IOS_ADD_TAGS) -buildmode=c-shared -o $(BINDIR)/$(LIBNAME)-amd64.dylib ./custom
	env GOOS=darwin GOARCH=amd64 CC="clang" CGO_CFLAGS="-target x86_64-apple-macos10.15" CGO_LDFLAGS="-target x86_64-apple-macos10.15" CGO_ENABLED=1 go build -trimpath -tags $(TAGS),$(IOS_ADD_TAGS) -ldflags="-w -s" -o $(BINDIR)/$(CLINAME)-amd64 ./cli

macos-arm64:
	mkdir -p $(BINDIR)
	env GOOS=darwin GOARCH=arm64 CC="clang" CGO_CFLAGS="-target arm64-apple-macos11.0" CGO_LDFLAGS="-target arm64-apple-macos11.0" CGO_ENABLED=1 go build -trimpath -tags $(TAGS),$(IOS_ADD_TAGS) -buildmode=c-shared -o $(BINDIR)/$(LIBNAME)-arm64.dylib ./custom
	env GOOS=darwin GOARCH=arm64 CC="clang" CGO_CFLAGS="-target arm64-apple-macos11.0" CGO_LDFLAGS="-target arm64-apple-macos11.0" CGO_ENABLED=1 go build -trimpath -tags $(TAGS),$(IOS_ADD_TAGS) -ldflags="-w -s" -o $(BINDIR)/$(CLINAME)-arm64 ./cli
	
macos-universal: macos-amd64 macos-arm64 
	lipo -create $(BINDIR)/$(LIBNAME)-amd64.dylib $(BINDIR)/$(LIBNAME)-arm64.dylib -output $(BINDIR)/$(LIBNAME).dylib
	lipo -create $(BINDIR)/$(CLINAME)-amd64 $(BINDIR)/$(CLINAME)-arm64 -output $(BINDIR)/$(CLINAME)
	chmod +x $(BINDIR)/$(CLINAME)
	rm -f $(BINDIR)/$(LIBNAME)-amd64.dylib $(BINDIR)/$(LIBNAME)-arm64.dylib $(BINDIR)/$(CLINAME)-amd64 $(BINDIR)/$(CLINAME)-arm64


clean:
	rm $(BINDIR)/*




release: # Create a new tag for release.	
	@bash -c '.github/change_version.sh'
	



