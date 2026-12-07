import yaml

with open("config.yaml") as fh:
    CONFIG = yaml.safe_load(fh)

BILLING_BASE_URL = CONFIG["services"]["billing"]["base_url"]
SHIPPING_BASE_URL = CONFIG["services"]["shipping"]["base_url"]
