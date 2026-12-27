package irc

import "github.com/paegun/holly/runtime"

// connAddr and deliveryAddr are the externs that channels.holly uses to address actors.
func connAddr(connID string) runtime.Addr { return runtime.Addr("conn/" + connID) }

// DeliveryAddr is the Delivery actor of channels.holly.
const DeliveryAddr runtime.Addr = "delivery"

func deliveryAddr() runtime.Addr { return DeliveryAddr }
