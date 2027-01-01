FGA_MODEL_DIR := internal/authz/model
FGA_TEST_GLOB := $(FGA_MODEL_DIR)/*.tests.yaml

FGA_MODEL := internal/authz/model/minder.fga
FGA_JSON_MODEL := internal/authz/model/minder.generated.json

.PHONY: authz-tests
authz-tests: authz-validate ## run authz tests
	fga model test --tests '$(FGA_TEST_GLOB)'

.PHONY: authz-validate
authz-validate:  ## validate the authz model
	@echo "* Validating authz model"
	@fga model validate --file internal/authz/model/minder.fga

.PHONY: authz-model
authz-model: authz-validate $(FGA_JSON_MODEL) ## validate and generate the authz model

$(FGA_JSON_MODEL): $(FGA_MODEL)
	@echo "* Generating JSON model"
	@fga model transform --file $(FGA_MODEL) | tee $(FGA_JSON_MODEL)