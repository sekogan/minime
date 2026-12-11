DEV_IMAGE ?= localhost/minime-dev

.PHONY: dev-image
dev-image:
	podman build --no-cache --pull=always --tag $(DEV_IMAGE) --file .config/Containerfile .config
	@echo 'Run "curb claude --rebuild" once to put curb on top of the new image.'
